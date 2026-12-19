package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"opshub/internal/store"
)

type Policy struct {
	Version int64   `json:"version"`
	Enabled bool    `json:"enabled"`
	Config  Routing `json:"config"`
	salt    [32]byte
}

var ErrPolicyChanged = errors.New("策略已被其他管理员更新，请刷新后重新编辑")

func (f *Forwarder) loadPolicy(row pgx.Row) (*Policy, error) {
	var p Policy
	var enc []byte
	if err := row.Scan(&p.Version, &p.Enabled, &enc); err != nil {
		return nil, err
	}
	if len(enc) == 0 {
		p.Config = DefaultRouting()
	} else {
		raw, err := f.box.Decrypt(enc)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &p.Config); err != nil {
			return nil, err
		}
		p.salt = sha256.Sum256(enc)
	}
	return &p, p.Config.Validate()
}

const policySQL = `SELECT version,enabled,config_enc FROM alert_routing WHERE singleton`

// The shared row lock pins the version until commit. Reuse compiled matchers
// within that version, including across a burst of upstream webhook requests.
func (f *Forwarder) activePolicy(ctx context.Context, tx pgx.Tx) (*Policy, error) {
	var version int64
	var enabled bool
	if err := tx.QueryRow(ctx, "SELECT version,enabled FROM alert_routing WHERE singleton FOR SHARE").Scan(&version, &enabled); err != nil {
		return nil, err
	}
	if !enabled {
		return &Policy{Version: version}, nil
	}
	if old := f.active.Load(); old != nil && old.Version == version {
		return old, nil
	}
	p, err := f.loadPolicy(tx.QueryRow(ctx, policySQL))
	if err == nil {
		f.active.Store(p)
	}
	return p, err
}

func (f *Forwarder) LoadPolicy(ctx context.Context) (*Policy, error) {
	return f.loadPolicy(f.store.Pool.QueryRow(ctx, policySQL))
}

// References only resolve against the current encrypted version. The raw URLs
// never leave the backend on reads, and stale editors cannot overwrite changes.
func (p *Policy) refs() map[string]string {
	out := map[string]string{}
	for i, r := range p.Config.Receivers {
		for j, h := range r.Hooks {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%x/%d/%d", p.salt, i, j)))
			out[fmt.Sprintf("secret://%x", sum[:16])] = h.URL
		}
	}
	return out
}
func (p *Policy) Public() Policy {
	out := *p
	out.Config = cloneConfig(&p.Config)
	refs := map[string]string{}
	for ref, u := range p.refs() {
		refs[u] = ref
	}
	for _, r := range out.Config.Receivers {
		for i, h := range r.Hooks {
			r.Hooks[i].URL = refs[h.URL]
		}
	}
	return out
}

func (p *Policy) Resolve(cfg *Routing) error {
	refs := p.refs()
	for _, r := range cfg.Receivers {
		for i, h := range r.Hooks {
			if strings.HasPrefix(strings.ToLower(h.URL), "secret:") {
				raw, ok := refs[h.URL]
				if !ok {
					return errors.New("Webhook 引用已失效，请刷新配置或重新填写地址")
				}
				r.Hooks[i].URL = raw
			}
		}
	}
	return cfg.Validate()
}

func (f *Forwarder) SavePolicy(ctx context.Context, next *Policy) (*Policy, error) {
	tx, err := f.store.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	prev, err := f.loadPolicy(tx.QueryRow(ctx, policySQL+" FOR UPDATE"))
	if err != nil {
		return nil, err
	}
	if prev.Version != next.Version {
		return nil, ErrPolicyChanged
	}
	raw, err := json.Marshal(next.Config)
	if err != nil {
		return nil, err
	}
	enc, err := f.box.Encrypt(raw)
	if err != nil {
		return nil, err
	}
	current, err := f.loadPolicy(tx.QueryRow(ctx, `UPDATE alert_routing SET config_enc=$1,enabled=$2,version=version+1,updated_at=now()
 WHERE singleton RETURNING version,enabled,config_enc`, enc, next.Enabled))
	if err != nil {
		return nil, err
	}
	// A new configuration must never deliver a pending notification to a removed
	// destination. Re-route only the tracked events, never historical alert rows.
	if !current.Enabled {
		if _, err = tx.Exec(ctx, "DELETE FROM alert_batches"); err != nil {
			return nil, err
		}
	} else if prev.Enabled {
		if err = reconcile(ctx, tx, &current.Config); err != nil {
			return nil, err
		}
	}
	if err = f.cancelRemoved(ctx, tx, current, prev.Enabled); err != nil {
		return nil, err
	}
	return current, tx.Commit(ctx)
}

// Keep unchanged webhook retries across edits. Changing membership or revoking
// a channel invalidates outstanding requests for that destination.
func (f *Forwarder) cancelRemoved(ctx context.Context, tx pgx.Tx, current *Policy, wasEnabled bool) error {
	rows, err := tx.Query(ctx, `SELECT id,recipient,url_enc,event,payload->>'receiver' FROM alert_deliveries FOR UPDATE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var recipient, event, receiver string
		var enc []byte
		if err = rows.Scan(&id, &recipient, &enc, &event, &receiver); err != nil {
			return err
		}
		dest, err := f.box.Decrypt(enc)
		if err != nil {
			return err
		}
		keep := false
		if current.Enabled || (!wasEnabled && event == "test") {
			for _, name := range current.Config.Expand(receiver, false) {
				if name+" · Webhook" != recipient {
					continue
				}
				for _, hook := range current.Config.Receiver(name).Hooks {
					if hook.URL == string(dest) {
						keep = true
						break
					}
				}
			}
		}
		if !keep {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	_, err = tx.Exec(ctx, `WITH cancelled AS (DELETE FROM alert_deliveries WHERE id=ANY($1::bigint[]) RETURNING recipient,event)
 INSERT INTO alert_forward_logs(recipient,event,status,error)
 SELECT recipient,event,'cancelled','发送策略已变更' FROM cancelled`, ids)
	return err
}

// Accept persists the alert and its grouped notification schedule together.
// Legacy forwarding runs only after commit and only with routing disabled.
func (f *Forwarder) Accept(ctx context.Context, a *store.Alert) (*store.Alert, error) {
	return f.accept(ctx, a, 0)
}

func (f *Forwarder) AcceptRuleEvent(ctx context.Context, event store.RuleEvent) error {
	_, err := f.accept(ctx, &event.Alert, event.ID)
	return err
}

func (f *Forwarder) accept(ctx context.Context, a *store.Alert, eventID int64) (*store.Alert, error) {
	tx, err := f.store.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	p, err := f.activePolicy(ctx, tx)
	if err != nil {
		return nil, err
	}
	if eventID > 0 {
		result, err := tx.Exec(ctx, "DELETE FROM alert_rule_events WHERE id=$1", eventID)
		if err != nil || result.RowsAffected() == 0 {
			return nil, err
		}
	}
	repeatRecovery := false
	if p.Enabled && a.Status == "resolved" {
		err = tx.QueryRow(ctx, `SELECT status='resolved' FROM alert_sources WHERE source=$1 AND fingerprint=$2 FOR UPDATE`, a.Source, a.Fingerprint).Scan(&repeatRecovery)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	saved, err := store.UpsertAlert(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	if p.Enabled && !repeatRecovery {
		// 静默不在入组时过滤：真正的判断点在 flushBatch（投递那一刻），
		// 这样 group_wait 期间新加的静默也能拦住通知。
		if err = schedule(ctx, tx, &p.Config, saved); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	if !p.Enabled {
		f.Dispatch(saved)
	}
	return saved, nil
}
