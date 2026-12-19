package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

// Forwarder 负责把规范化后的告警异步推送到启用的转发目标，最多尝试 3 次并记日志。
type Forwarder struct {
	store  *store.Store
	client *http.Client
	box    *crypto.Box
	active atomic.Pointer[Policy]
	// silence 缓存当前生效的静默快照，避免每个分组/每次投递都回源查库。
	silence atomic.Value
}

func NewForwarder(st *store.Store, box *crypto.Box) *Forwarder {
	f := &Forwarder{store: st, box: box, client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	// 预热成空快照而不是留 nil：atomic.Value 存过不同类型会 panic，
	// 且空快照等价于「当前没有静默」，与首次启动的真实情况一致。
	f.silence.Store(silenceSnapshot{at: time.Time{}})
	return f
}

// execer 是 *pgxpool.Pool 与 pgx.Tx 的公共子集，用于「有时在事务里、有时不在」的写入。
type execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func matchFilter(target *store.AlertTarget, a *store.Alert) bool {
	if target.FilterSource != "" && target.FilterSource != a.Source {
		return false
	}
	if target.FilterSeverity != "" {
		found := false
		for _, s := range strings.Split(target.FilterSeverity, ",") {
			if strings.TrimSpace(s) == a.Severity {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Dispatch 异步分发到所有匹配的启用目标；不阻塞 webhook 响应。
// 直转通道（发送策略停用时）同样遵守静默：静默是「这条告警现在别烦人」，
// 与走哪条投递链路无关，漏掉这里会出现「策略关了静默就失效」的错觉。
func (f *Forwarder) Dispatch(alert *store.Alert) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		// 恢复事件不受静默影响，判断收在 Suppressed 里，与 flushBatch 共用同一口径：
		// 两边各写一遍状态判断，迟早会在某个部署状态下出现行为差异。
		if silence := f.silences(ctx).Suppressed(alert); silence != nil {
			f.logSilencedAsync(ctx, alert, silence)
			return
		}
		targets, err := f.store.ListAlertTargets(ctx, true)
		if err != nil {
			return
		}
		var wg sync.WaitGroup
		for _, t := range targets {
			if !matchFilter(t, alert) {
				continue
			}
			wg.Add(1)
			go func(t *store.AlertTarget) {
				defer wg.Done()
				status, code, errMsg := f.sendWithRetry(ctx, t, alert, "alert")
				f.store.InsertForwardLog(context.Background(), t.ID, &alert.ID, "alert", status, code, errMsg)
			}(t)
		}
		wg.Wait()
	}()
}

// logSilenced 在转发日志里留一条 skipped 记录。
// 不留痕的话，用户只能看到「告警进了列表但没通知」，无法区分是静默生效还是投递失败。
func (f *Forwarder) writeSilencedLog(ctx context.Context, db execer, a *store.Alert, s *Silence, event string) error {
	reason := "已被静默"
	if s.Reason != "" {
		reason = "已被静默：" + s.Reason
	}
	_, err := db.Exec(ctx, `INSERT INTO alert_forward_logs(recipient,alert_id,event,status,error)
		VALUES($1,$2,$3,'skipped',$4)`, "静默规则", a.ID, event, reason)
	return err
}

// logSilenced 是事务版本，供 flushBatch 与入队日志同事务提交。
func (f *Forwarder) logSilenced(ctx context.Context, tx pgx.Tx, a *store.Alert, s *Silence) error {
	// 一个分组里的告警可能命中同一条静默很多次。按静默去重只在日志层面做没有意义，
	// 逐条记录反而能让用户按下告警 ID 查到「这条为什么没发」，所以照实写。
	return f.writeSilencedLog(ctx, tx, a, s, "alert")
}

// logSilencedAsync 给旧直转通道用，那里没有外层事务。
func (f *Forwarder) logSilencedAsync(ctx context.Context, a *store.Alert, s *Silence) {
	_ = f.writeSilencedLog(ctx, f.store.Pool, a, s, "alert")
}

// SendTest 同步测试推送；返回 HTTP 状态码与错误信息。
func (f *Forwarder) SendTest(ctx context.Context, t *store.AlertTarget) (int, string) {
	now := time.Now()
	fake := &store.Alert{
		ID: "00000000-0000-0000-0000-000000000000", Source: "opshub-test", Fingerprint: "opshub-test",
		Status: "firing", Severity: "info", Title: "OpsHub 测试告警",
		Summary: "这是一条来自 OpsHub 的转发通道测试消息", Labels: map[string]any{"test": "true"},
		Annotations: map[string]any{}, StartsAt: now, Raw: map[string]any{},
	}
	status, code, errMsg := f.sendWithRetry(ctx, t, fake, "test")
	f.store.InsertForwardLog(ctx, t.ID, nil, "test", status, code, errMsg)
	return code, errMsg
}

type forwardPayload struct {
	Event       string         `json:"event"`
	AlertID     string         `json:"alertId"`
	Source      string         `json:"source"`
	Fingerprint string         `json:"fingerprint"`
	Status      string         `json:"status"`
	Severity    string         `json:"severity"`
	Title       string         `json:"title"`
	Summary     string         `json:"summary"`
	Labels      map[string]any `json:"labels"`
	Annotations map[string]any `json:"annotations"`
	StartsAt    time.Time      `json:"startsAt"`
	EndsAt      *time.Time     `json:"endsAt,omitempty"`
	SentAt      time.Time      `json:"sentAt"`
}

func (f *Forwarder) sendWithRetry(ctx context.Context, t *store.AlertTarget, a *store.Alert, event string) (string, int, string) {
	payload, _ := json.Marshal(forwardPayload{
		Event: event, AlertID: a.ID, Source: a.Source, Fingerprint: a.Fingerprint, Status: a.Status,
		Severity: a.Severity, Title: a.Title, Summary: a.Summary, Labels: a.Labels, Annotations: a.Annotations,
		StartsAt: a.StartsAt, EndsAt: a.EndsAt, SentAt: time.Now(),
	})
	backoff := []time.Duration{0, time.Second, 3 * time.Second}
	var lastCode int
	var lastErr string
	for attempt, wait := range backoff {
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return "failed", lastCode, "context canceled"
			}
		}
		code, errMsg, retryable := f.sendOnce(ctx, t, payload)
		lastCode, lastErr = code, errMsg
		if errMsg == "" {
			return "success", code, ""
		}
		if !retryable || attempt == len(backoff)-1 {
			break
		}
	}
	return "failed", lastCode, lastErr
}

func (f *Forwarder) sendOnce(ctx context.Context, t *store.AlertTarget, payload []byte) (int, string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(payload))
	if err != nil {
		return 0, "推送地址无效", false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opshub-forwarder/1.0")
	req.Header.Set("X-OpsHub-Event", "alert")
	if sig := crypto.Sign(t.Secret, payload); sig != "" {
		req.Header.Set("X-OpsHub-Signature", "sha256="+sig)
	}
	for k, v := range t.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, "推送失败，请检查网络、地址和 TLS 证书", true
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, "", false
	}
	retryable := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
	return resp.StatusCode, fmt.Sprintf("Webhook 返回 HTTP %d", resp.StatusCode), retryable
}
