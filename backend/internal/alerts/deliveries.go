package alerts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"opshub/internal/store"
)

func (f *Forwarder) enqueue(ctx context.Context, tx pgx.Tx, r *Receiver, b batch, event string, items []*store.Alert) error {
	if r == nil {
		return errors.New("找不到通知接收者")
	}
	if r.UserID != "" {
		msg := makeEnvelope(b, items, allowsResolved(r.SendResolved))
		if len(msg.Alerts) > 0 {
			tag, err := tx.Exec(ctx, `INSERT INTO alert_inbox(user_id,recipient,event,payload)
 SELECT id,$2,$3,$4 FROM users WHERE id=$1 AND NOT disabled`, r.UserID, r.Name, event, msg)
			if err != nil {
				return err
			}
			status, reason := "success", ""
			if tag.RowsAffected() == 0 {
				status, reason = "failed", "账号已禁用或删除"
			}
			if _, err = tx.Exec(ctx, `INSERT INTO alert_forward_logs(recipient,event,status,error) VALUES($1,$2,$3,$4)`, r.Name+" · 站内", event, status, reason); err != nil {
				return err
			}
		}
	}
	for _, h := range r.Hooks {
		msg := makeEnvelope(b, items, allowsResolved(h.SendResolved))
		if len(msg.Alerts) == 0 {
			continue
		}
		enc, err := f.box.Encrypt([]byte(h.URL))
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO alert_deliveries(recipient,event,url_enc,payload) VALUES($1,$2,$3,$4)`, r.Name+" · Webhook", event, enc, msg); err != nil {
			return err
		}
	}
	return nil
}

var ErrNoRecipient = errors.New("请选择包含有效通知渠道的已保存接收者")

func (f *Forwarder) TestReceiver(ctx context.Context, name string, version int64) ([]string, error) {
	tx, err := f.store.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	p, err := f.loadPolicy(tx.QueryRow(ctx, policySQL+" FOR SHARE"))
	if err != nil {
		return nil, err
	}
	if version != p.Version {
		return nil, ErrPolicyChanged
	}
	names := p.Config.Expand(name, false)
	if len(names) == 0 {
		return nil, ErrNoRecipient
	}
	fake := &store.Alert{Source: "opshub-test", Title: "OpsHub 通知测试", Summary: "这是一条测试消息，无需处理。", Severity: "info", Status: "firing", Fingerprint: "opshub-test", StartsAt: time.Now()}
	for _, n := range names {
		b := batch{Key: "test", Receiver: name, Recipient: n, Labels: map[string]string{"alertname": fake.Title}}
		if err = f.enqueue(ctx, tx, p.Config.Receiver(n), b, "test", []*store.Alert{fake}); err != nil {
			return nil, err
		}
	}
	return names, tx.Commit(ctx)
}

func (f *Forwarder) postEnvelope(ctx context.Context, enc, body []byte, id int64) (int, string, bool) {
	raw, err := f.box.Decrypt(enc)
	if err != nil {
		return 0, "无法解密目标地址", false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(raw), bytes.NewReader(body))
	if err != nil {
		return 0, "目标地址格式无效", false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OpsHub-Alertmanager/1.0")
	req.Header.Set("X-OpsHub-Delivery", fmt.Sprint(id))
	resp, err := f.client.Do(req)
	// net/http errors often contain the entire URL. Never log them or the response body.
	if err != nil {
		return 0, "请求失败，请检查地址、网络和 TLS 证书", true
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	code := resp.StatusCode
	if code >= 200 && code < 300 {
		return code, "", false
	}
	return code, fmt.Sprintf("Webhook 返回 HTTP %d", code), code == 429 || code >= 500
}

func (f *Forwarder) deliver(ctx context.Context) (bool, error) {
	var id int64
	var enc, body []byte
	var attempt int
	// A timed lease allows recovery after process crashes. Network sends happen
	// outside transactions. Matching attempts protect against stale workers.
	err := f.store.Pool.QueryRow(ctx, `WITH candidate AS (
 SELECT id FROM alert_deliveries WHERE due<=now() ORDER BY due,id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE alert_deliveries d SET attempts=d.attempts+1,due=now()+interval '45 seconds'
 FROM candidate c WHERE d.id=c.id RETURNING d.id,d.url_enc,d.payload,d.attempts`).Scan(&id, &enc, &body, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	code, reason, retry := f.postEnvelope(ctx, enc, body, id)
	if retry && attempt < 3 {
		_, err = f.store.Pool.Exec(ctx, `UPDATE alert_deliveries SET due=now()+$3::int*interval '1 second' WHERE id=$1 AND attempts=$2`, id, attempt, 2*attempt-1)
		return true, err
	}
	status := "success"
	if reason != "" {
		status = "failed"
	}
	_, err = f.store.Pool.Exec(ctx, `WITH sent AS (DELETE FROM alert_deliveries WHERE id=$1 AND attempts=$2 RETURNING recipient,event)
 INSERT INTO alert_forward_logs(recipient,event,status,http_status,error) SELECT recipient,event,$3,$4,$5 FROM sent`, id, attempt, status, code, reason)
	return true, err
}

// FlushOnce 同步处理一个到期分组，供测试和诊断脚本使用（等同后台循环跑一轮）。
func (f *Forwarder) FlushOnce(ctx context.Context) (bool, error) { return f.flushBatch(ctx) }

// Use bounded, independent worker pools so a slow remote never delays inbox writes.
func (f *Forwarder) Run(ctx context.Context) {
	loop := func(fn func(context.Context) (bool, error)) {
		for ctx.Err() == nil {
			work, cancel := context.WithTimeout(ctx, 20*time.Second)
			more, err := fn(work)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("通知队列处理失败 (%T)", err)
			}
			if more && err == nil {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
	var workers sync.WaitGroup
	for i := 0; i < 3; i++ {
		workers.Go(func() { loop(f.deliver) })
	}
	loop(f.flushBatch)
	workers.Wait()
}
