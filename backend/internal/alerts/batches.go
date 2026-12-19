package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"opshub/internal/store"
)

func stringsOf(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = fmt.Sprint(v)
	}
	return out
}

func notificationLabels(a *store.Alert) map[string]string {
	labels := stringsOf(a.Labels)
	labels["source"] = a.Source
	if labels["alertname"] == "" {
		labels["alertname"] = a.Title
	}
	if labels["severity"] == "" {
		labels["severity"] = a.Severity
	}
	return labels
}

type batch struct {
	Key, Receiver, Recipient string
	Labels                   map[string]string
	Wait, Interval, Repeat   int64
}

func (cfg *Routing) batches(a *store.Alert) []batch {
	labels := notificationLabels(a)
	matched := cfg.Preview(labels, a.Status)
	out := []batch{}
	seen := map[string]bool{}
	for _, m := range matched.Matches {
		group := map[string]string{}
		for _, k := range m.GroupBy {
			if k == "..." {
				group = labels
				break
			}
			if v, ok := labels[k]; ok {
				group[k] = v
			}
			if k == "status" {
				group[k] = a.Status
			}
		}
		wait, _ := ruleDuration(m.Wait, 0)
		interval, _ := ruleDuration(m.Interval, 0)
		repeat, _ := ruleDuration(m.Repeat, 0)
		repeat = ((repeat + interval - 1) / interval) * interval
		for _, recipient := range m.Recipients {
			if seen[recipient] {
				continue
			}
			seen[recipient] = true
			b := batch{Receiver: m.Receiver, Recipient: recipient, Labels: group, Wait: wait.Milliseconds(), Interval: interval.Milliseconds(), Repeat: repeat.Milliseconds()}
			data, _ := json.Marshal(b)
			b.Key = fmt.Sprintf("%x", sha256.Sum256(data))
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func schedule(ctx context.Context, tx pgx.Tx, cfg *Routing, a *store.Alert) error {
	keys := []string{}
	for _, b := range cfg.batches(a) {
		keys = append(keys, b.Key)
		// Serialize group transitions, not network I/O. Repeated upstream firings
		// update alert_sources without postponing the wait or starting a new send.
		if _, err := tx.Exec(ctx, `INSERT INTO alert_batches(key,receiver,recipient,group_labels,interval_ms,repeat_ms,due)
 VALUES($1,$2,$3,$4,$5,$6,now()+$7::bigint*interval '1ms') ON CONFLICT(key) DO UPDATE SET key=EXCLUDED.key`,
			b.Key, b.Receiver, b.Recipient, b.Labels, b.Interval, b.Repeat, b.Wait); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO alert_batch_members(batch_key,alert_id,status,notified)
 VALUES($1,$2,$3,$3='resolved' AND NOT EXISTS (
 SELECT 1 FROM alert_batch_members m JOIN alert_batches b ON b.key=m.batch_key
 WHERE m.alert_id=$2 AND b.recipient=$4 AND NOT m.notified)) ON CONFLICT(batch_key,alert_id) DO UPDATE SET status=$3
 WHERE alert_batch_members.status<>$3`, b.Key, a.ID, a.Status, b.Recipient)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if _, err = tx.Exec(ctx, `UPDATE alert_batches SET due=least(due,last_sent+interval_ms*interval '1ms')
 WHERE key=$1 AND last_sent IS NOT NULL`, b.Key); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM alert_batch_members WHERE alert_id=$1 AND NOT (batch_key=ANY($2::text[]))`, a.ID, keys)
	return err
}

const memberSQL = `SELECT a.id, a.source, a.fingerprint, a.title, a.severity, a.summary, a.labels, a.annotations, a.status, a.starts_at, a.ends_at FROM alert_sources a `

func memberAlerts(ctx context.Context, tx pgx.Tx, query string, args ...any) ([]*store.Alert, error) {
	rows, err := tx.Query(ctx, memberSQL+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*store.Alert
	for rows.Next() {
		a := &store.Alert{}
		if err = rows.Scan(&a.ID, &a.Source, &a.Fingerprint, &a.Title, &a.Severity, &a.Summary, &a.Labels, &a.Annotations, &a.Status, &a.StartsAt, &a.EndsAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func reconcile(ctx context.Context, tx pgx.Tx, cfg *Routing) error {
	items, err := memberAlerts(ctx, tx, `WHERE EXISTS(SELECT 1 FROM alert_batch_members m WHERE m.alert_id=a.id)`)
	if err != nil {
		return err
	}
	for _, a := range items {
		if err = schedule(ctx, tx, cfg, a); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM alert_batches b WHERE NOT EXISTS(SELECT 1 FROM alert_batch_members m WHERE m.batch_key=b.key)`)
	return err
}

// flushBatch materializes one due group. Claim, inbox writes, delivery enqueue
// and advancing the timer share one transaction, also with multiple replicas.
func (f *Forwarder) flushBatch(ctx context.Context) (bool, error) {
	tx, err := f.store.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	p, err := f.activePolicy(ctx, tx)
	if err != nil || !p.Enabled {
		return false, err
	}
	var b batch
	err = tx.QueryRow(ctx, `SELECT key,receiver,recipient,group_labels FROM alert_batches
 WHERE due <= now() ORDER BY due LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&b.Key, &b.Receiver, &b.Recipient, &b.Labels)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	items, err := memberAlerts(ctx, tx, `JOIN alert_batch_members m ON m.alert_id=a.id
 WHERE m.batch_key=$1 AND (m.status='firing' OR m.notified) ORDER BY a.id`, b.Key)
	if err != nil {
		return false, err
	}
	// 静默在投递这一刻判断，而不是入组时：
	// 入组发生在告警刚推进来的时候，此后到真正发送之间可能隔了 group_wait，
	// 用户可以在这段时间里补建静默——那也必须生效。反过来，静默在分组等待期间
	// 到期时也应当照常发出。用「发送时刻」这一个时间点判断能同时满足两种情况。
	// 恢复事件不静默的判断收在 Suppressed 里，与直转通道共用同一口径。
	var kept []*store.Alert
	if len(items) > 0 {
		set := f.silences(ctx)
		for _, a := range items {
			hit := set.Suppressed(a)
			if hit == nil {
				kept = append(kept, a)
				continue
			}
			if err = f.logSilenced(ctx, tx, a, hit); err != nil {
				return false, err
			}
		}
	}
	items = kept
	if len(items) > 0 {
		if err = f.enqueue(ctx, tx, p.Config.Receiver(b.Recipient), b, "alert", items); err != nil {
			return false, err
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM alert_batch_members WHERE batch_key=$1 AND status='resolved'`, b.Key); err != nil {
		return false, err
	}
	notified, err := tx.Exec(ctx, `UPDATE alert_batch_members SET notified=true WHERE batch_key=$1`, b.Key)
	if err != nil {
		return false, err
	}
	if notified.RowsAffected() == 0 {
		_, err = tx.Exec(ctx, "DELETE FROM alert_batches WHERE key=$1", b.Key)
	} else {
		_, err = tx.Exec(ctx, `UPDATE alert_batches SET last_sent=now(),due=now()+repeat_ms*interval '1ms' WHERE key=$1`, b.Key)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// Each delivery uses an Alertmanager v4 webhook body. Only normalized fields
// are included, never the incoming raw request or routing secrets.
type notification struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	Fingerprint  string            `json:"fingerprint"`
	GeneratorURL string            `json:"generatorURL"`
}

type envelope struct {
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	Receiver          string            `json:"receiver"`
	Status            string            `json:"status"`
	Alerts            []notification    `json:"alerts"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	TruncatedAlerts   int               `json:"truncatedAlerts"`
}

func intersection(prev, cur map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range cur {
		if old, ok := prev[k]; prev == nil || ok && old == v {
			out[k] = v
		}
	}
	return out
}
func makeEnvelope(b batch, items []*store.Alert, resolved bool) envelope {
	msg := envelope{Version: "4", GroupKey: b.Key, Receiver: b.Receiver, Status: "resolved", GroupLabels: b.Labels}
	for _, a := range items {
		if a.Status == "resolved" && !resolved {
			continue
		}
		if a.Status == "firing" {
			msg.Status = "firing"
		}
		if len(msg.Alerts) >= 200 {
			msg.TruncatedAlerts++
			continue
		}
		n := notification{Status: a.Status, Labels: notificationLabels(a), Annotations: stringsOf(a.Annotations), StartsAt: a.StartsAt, Fingerprint: a.Fingerprint}
		if a.EndsAt != nil {
			n.EndsAt = *a.EndsAt
		}
		if n.Annotations["summary"] == "" {
			n.Annotations["summary"] = a.Summary
		}
		msg.CommonLabels = intersection(msg.CommonLabels, n.Labels)
		msg.CommonAnnotations = intersection(msg.CommonAnnotations, n.Annotations)
		msg.Alerts = append(msg.Alerts, n)
	}
	return msg
}
