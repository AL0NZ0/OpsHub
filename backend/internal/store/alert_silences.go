package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrSilenceExpired 表示静默的结束时间不晚于开始时间，创建出来也永远不会生效。
var ErrSilenceExpired = errors.New("静默结束时间必须晚于开始时间")

// Silence 是一条告警静默。Matchers 与发送策略使用同一套语法，
// 例如 severity="critical"、alertname=~"Disk.*"、team!="platform"。
type Silence struct {
	ID          string    `json:"id"`
	Matchers    []string  `json:"matchers"`
	StartsAt    time.Time `json:"startsAt"`
	EndsAt      time.Time `json:"endsAt"`
	Comment     string    `json:"comment"`
	CreatedBy   string    `json:"createdBy"`
	CreatedByID string    `json:"createdById"`
	CreatedAt   time.Time `json:"createdAt"`
	// Permanent 是 ends_at 的派生标记，接口直接下发，省得前端各自判断哨兵值。
	Permanent bool `json:"permanent"`
}

// PermanentSilenceEnd 是「永久静默」的结束时间哨兵。
//
// 没有用 NULL 表示永久：ends_at 上有 NOT NULL 和 ends_at > starts_at 两条约束，
// 改成可空要连带改索引、Active 判断和所有扫描逻辑，收益却很有限。
// 用远期时间戳能保持「区间左闭右开」这一个模型不变，求值、排序、列表全都照旧，
// 只是 ends_at 落在这个值上时按「永久」展示（见 IsPermanent）。
//
// 选 9999-12-31 而不是 time.Time 零值或 2038：Postgres 的 timestamptz 支持到
// 294276 年，而前端 Date 到 275760 年，9999 在两边都安全，且一眼能看出是哨兵。
//
// 时分秒必须归零，不能取 23:59:59。pgx 扫描 timestamptz 返回的是本地时区的时间，
// 容器 TZ 为 Asia/Shanghai(+08:00) 时 23:59:59Z 会变成 10000-01-01 07:59:59+08:00，
// 年份 10000 超出 Go time.Time.MarshalJSON 允许的 [0,9999]，序列化直接报
// "year outside of range"，而 gin 已经先写了 200 头，最终表现为接口 200 空 body。
// 归零后最坏情况是 UTC-12 的 9999-12-30 12:00 或 UTC+14 的 9999-12-31 14:00，
// 都稳稳落在 9999 年以内；时区偏移的现实边界就是 ±14 小时。
var PermanentSilenceEnd = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// IsPermanent 判断这条静默是否永久生效。按日期比较而不是精确相等：
// 哨兵值经过数据库往返可能带上时区偏移，逐纳秒比对很容易误判。
func (s *Silence) IsPermanent() bool {
	return !s.EndsAt.Before(PermanentSilenceEnd.Add(-24 * time.Hour))
}

// Active 报告静默在 at 时刻是否处于生效区间，区间左闭右开。
func (s *Silence) Active(at time.Time) bool {
	return !at.Before(s.StartsAt) && at.Before(s.EndsAt)
}

const silenceColumns = `id, matchers, starts_at, ends_at, comment, created_by, COALESCE(created_by_id::text,''), created_at`

func scanSilence(row interface{ Scan(...any) error }) (*Silence, error) {
	s := &Silence{}
	if err := row.Scan(&s.ID, &s.Matchers, &s.StartsAt, &s.EndsAt, &s.Comment, &s.CreatedBy, &s.CreatedByID, &s.CreatedAt); err != nil {
		return nil, err
	}
	s.Permanent = s.IsPermanent()
	return s, nil
}

func (s *Store) ListSilences(ctx context.Context) ([]*Silence, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+silenceColumns+` FROM alert_silences ORDER BY ends_at DESC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Silence{}
	for rows.Next() {
		item, err := scanSilence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ActiveSilences 只取当前生效的静默，供求值链路判断是否吞掉通知。
func (s *Store) ActiveSilences(ctx context.Context, at time.Time) ([]*Silence, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+silenceColumns+` FROM alert_silences
 WHERE starts_at<=$1 AND ends_at>$1 ORDER BY ends_at`, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Silence{}
	for rows.Next() {
		item, err := scanSilence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) CreateSilence(ctx context.Context, in *Silence) (*Silence, error) {
	if !in.EndsAt.After(in.StartsAt) {
		return nil, ErrSilenceExpired
	}
	var byID any
	if in.CreatedByID != "" && isUUID(in.CreatedByID) {
		byID = in.CreatedByID
	}
	row := s.Pool.QueryRow(ctx, `INSERT INTO alert_silences(matchers, starts_at, ends_at, comment, created_by, created_by_id)
 VALUES($1,$2,$3,$4,$5,$6) RETURNING `+silenceColumns, in.Matchers, in.StartsAt, in.EndsAt, in.Comment, in.CreatedBy, byID)
	return scanSilence(row)
}

func (s *Store) DeleteSilence(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM alert_silences WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// PruneSilences 删除已经结束超过 before 的静默，避免列表无限增长。
// 永久静默的 ends_at 是远期哨兵，永远不会满足 ends_at < before，因此不会被清掉。
func (s *Store) PruneSilences(ctx context.Context, before time.Time) (int64, error) {
	ct, err := s.Pool.Exec(ctx, `DELETE FROM alert_silences WHERE ends_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

// silenceVolatileLabels 用于预填时跳过会随环境漂移、带上就别想命中第二次的标签。
// uid 是 k8s 对象重建就变的值，replica 系是 Prometheus HA 副本标识——
// 把这类标签填进静默条件，等于静默了一条永远不再出现的告警。
var silenceVolatileLabels = map[string]bool{
	"uid": true, "replica": true, "prometheus_replica": true,
}

// silenceLabelPriority 决定预填顺序。只是排序偏好，不决定取哪些：
// 按「越靠前越可能是用户想限定的维度」排，用户删掉后面的行就能放宽范围。
// k8s_cluster 和 cluster 都列上：k8s 告警用前者，自建 Prometheus 用后者。
var silenceLabelPriority = []string{
	"alertname", "severity",
	"k8s_cluster", "cluster",
	"namespace", "deployment", "statefulset", "daemonset", "pod", "container",
	"instance", "node", "job",
	"service", "endpoint",
}

// SilenceCandidates 用与求值一致的方式取出标签值，供「静默这条告警」预填匹配条件。
// 放在 store 里是因为它只依赖 Alert 的字段，接口层不该自己拼标签。
//
// 这里刻意带全告警的所有标签，而不是只挑几个常见键：不同来源的告警标签集差别很大
// （k8s 用 k8s_cluster、宿主机用 instance、业务告警可能只有 rule_id），
// 写死白名单的结果是「填进去的条件根本匹配不到东西」。
func SilenceCandidates(a *Alert) []string {
	out := []string{}
	add := func(key string, v any) {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s == "" || s == "<nil>" {
			return
		}
		// 转义必须与 parseMatchers 的 strconv.Unquote 对齐，否则含引号的值会解析失败。
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `"`, `\"`)
		out = append(out, key+`="`+s+`"`)
	}
	keys := make([]string, 0, len(a.Labels))
	for k := range a.Labels {
		if silenceVolatileLabels[k] {
			continue
		}
		keys = append(keys, k)
	}
	// 按优先级排序，同优先级按字母序，保证同一个告警每次打开表单顺序一致。
	rank := make(map[string]int, len(silenceLabelPriority))
	for i, k := range silenceLabelPriority {
		rank[k] = i
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, iok := rank[keys[i]]
		rj, jok := rank[keys[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok:
			return true
		case jok:
			return false
		}
		return keys[i] < keys[j]
	})
	// alertname 放在最前：没有这个标签时用标题补上，否则用户只能靠别的条件猜。
	if _, ok := a.Labels["alertname"]; !ok && a.Title != "" {
		add("alertname", a.Title)
	}
	for _, key := range keys {
		// 单条静默上限 32 个条件，留出标题补位的余量。
		if len(out) >= 31 {
			break
		}
		add(key, a.Labels[key])
	}
	return out
}
