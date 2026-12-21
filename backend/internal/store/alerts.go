package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

type Alert struct {
	ID            string         `json:"id"`
	Source        string         `json:"source"`
	Fingerprint   string         `json:"fingerprint"`
	Status        string         `json:"status"`
	Severity      string         `json:"severity"`
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Labels        map[string]any `json:"labels"`
	Annotations   map[string]any `json:"annotations"`
	StartsAt      time.Time      `json:"startsAt"`
	EndsAt        *time.Time     `json:"endsAt"`
	LastSeenAt    time.Time      `json:"lastSeenAt"`
	ReceivedCount int            `json:"receivedCount"`
	Raw           map[string]any `json:"raw"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
}

type AlertFilter struct {
	Compact  bool
	Source   string
	Status   string
	Severity string
	Search   string
	Limit    int
	Offset   int
	// ExcludeIDs 排除这些告警 id，用于列表默认隐藏已被静默的告警。
	//
	// 静默判定必须留在 Go 侧（matcher 支持 =~ 正则，SQL 里另写一套 jsonb
	// 匹配必然与投递链路分叉），所以被静默的 id 先在接口层算好再传进来。
	// 放在 WHERE 里而不是「取一页再在内存里剔除」，是为了让分页和 total
	// 都保持精确——否则一页 50 条里有 3 条被静默，用户只看得到 47 条，
	// 翻页还会错位。
	ExcludeIDs []string
}

type AlertTarget struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	URL            string            `json:"url"`
	Secret         string            `json:"secret"`
	Headers        map[string]string `json:"headers"`
	Enabled        bool              `json:"enabled"`
	FilterSource   string            `json:"filterSource"`
	FilterSeverity string            `json:"filterSeverity"`
	CreatedAt      time.Time         `json:"createdAt"`
	UpdatedAt      time.Time         `json:"updatedAt"`
}

type ForwardLog struct {
	ID         int64     `json:"id"`
	TargetID   string    `json:"targetId"`
	TargetName string    `json:"targetName"`
	AlertID    *string   `json:"alertId"`
	Event      string    `json:"event"`
	Status     string    `json:"status"`
	HTTPStatus int       `json:"httpStatus"`
	Error      string    `json:"error"`
	CreatedAt  time.Time `json:"createdAt"`
}

func jsonb(v any) []byte {
	if v == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// UpsertAlert 按 (source, fingerprint) 去重：重复推送只刷新状态与计数。
func (s *Store) UpsertAlert(ctx context.Context, a *Alert) (*Alert, error) {
	return UpsertAlert(ctx, s.Pool, a)
}

// UpsertAlert also accepts a transaction, so routing and ingestion commit together.
func UpsertAlert(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, a *Alert) (*Alert, error) {
	out := &Alert{}
	var labels, annotations, raw []byte
	err := db.QueryRow(ctx, `INSERT INTO alert_sources
		(source, fingerprint, status, severity, title, summary, labels, annotations, starts_at, ends_at, last_seen_at, received_count, raw)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now(),1,$11)
		ON CONFLICT (source, fingerprint) DO UPDATE SET
			status=EXCLUDED.status, severity=EXCLUDED.severity, title=EXCLUDED.title, summary=EXCLUDED.summary,
			labels=EXCLUDED.labels, annotations=EXCLUDED.annotations,
			starts_at=CASE WHEN alert_sources.status='resolved' AND EXCLUDED.status='firing' THEN EXCLUDED.starts_at
  WHEN alert_sources.starts_at < EXCLUDED.starts_at THEN alert_sources.starts_at ELSE EXCLUDED.starts_at END,
			ends_at=EXCLUDED.ends_at, last_seen_at=now(), received_count=alert_sources.received_count+1,
			raw=EXCLUDED.raw, updated_at=now()
		RETURNING id, source, fingerprint, status, severity, title, summary, labels, annotations, starts_at, ends_at,
			last_seen_at, received_count, raw, created_at, updated_at`,
		a.Source, a.Fingerprint, a.Status, a.Severity, a.Title, a.Summary, jsonb(a.Labels), jsonb(a.Annotations),
		a.StartsAt, a.EndsAt, jsonb(a.Raw)).
		Scan(&out.ID, &out.Source, &out.Fingerprint, &out.Status, &out.Severity, &out.Title, &out.Summary,
			&labels, &annotations, &out.StartsAt, &out.EndsAt, &out.LastSeenAt, &out.ReceivedCount, &raw,
			&out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(labels, &out.Labels)
	_ = json.Unmarshal(annotations, &out.Annotations)
	_ = json.Unmarshal(raw, &out.Raw)
	return out, nil
}

// alertWhere 把过滤器拼成 WHERE 子句与参数，ListAlerts 和 CountAlerts 共用，
// 避免两处各写一套条件导致「列表条数和总数对不上」这类难查的偏差。
func alertWhere(f AlertFilter) (string, []any) {
	where := `WHERE 1=1`
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + cond + " = $" + itoa(len(args))
	}
	if f.Source != "" {
		add("source", f.Source)
	}
	if f.Status != "" {
		add("status", f.Status)
	}
	if f.Severity != "" {
		add("severity", f.Severity)
	}
	if f.Search != "" {
		args = append(args, "%"+f.Search+"%")
		n := itoa(len(args))
		where += " AND (title ILIKE $" + n + " OR summary ILIKE $" + n + ")"
	}
	if len(f.ExcludeIDs) > 0 {
		args = append(args, f.ExcludeIDs)
		where += " AND NOT (id = ANY($" + itoa(len(args)) + "::uuid[]))"
	}
	return where, args
}

func (s *Store) ListAlerts(ctx context.Context, f AlertFilter) ([]*Alert, int, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	where, args := alertWhere(f)
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_sources `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.Limit, f.Offset)
	rawColumn := "raw"
	if f.Compact {
		rawColumn = "NULL::jsonb"
	}
	q := `SELECT id, source, fingerprint, status, severity, title, summary, labels, annotations, starts_at, ends_at,
		last_seen_at, received_count, ` + rawColumn + `, created_at, updated_at FROM alert_sources ` + where +
		` ORDER BY last_seen_at DESC, id DESC LIMIT $` + itoa(len(args)-1) + ` OFFSET $` + itoa(len(args))
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Alert{}
	for rows.Next() {
		a := &Alert{}
		var labels, annotations, raw []byte
		if err := rows.Scan(&a.ID, &a.Source, &a.Fingerprint, &a.Status, &a.Severity, &a.Title, &a.Summary,
			&labels, &annotations, &a.StartsAt, &a.EndsAt, &a.LastSeenAt, &a.ReceivedCount, &raw,
			&a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(labels, &a.Labels)
		_ = json.Unmarshal(annotations, &a.Annotations)
		if !f.Compact {
			_ = json.Unmarshal(raw, &a.Raw)
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (s *Store) GetAlert(ctx context.Context, id string) (*Alert, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	a := &Alert{}
	var labels, annotations, raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT id, source, fingerprint, status, severity, title, summary, labels, annotations,
		starts_at, ends_at, last_seen_at, received_count, raw, created_at, updated_at FROM alert_sources WHERE id=$1`, id).
		Scan(&a.ID, &a.Source, &a.Fingerprint, &a.Status, &a.Severity, &a.Title, &a.Summary,
			&labels, &annotations, &a.StartsAt, &a.EndsAt, &a.LastSeenAt, &a.ReceivedCount, &raw,
			&a.CreatedAt, &a.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(labels, &a.Labels)
	_ = json.Unmarshal(annotations, &a.Annotations)
	_ = json.Unmarshal(raw, &a.Raw)
	return a, nil
}

func (s *Store) AlertStats(ctx context.Context) (map[string]int, error) {
	rows, err := s.Pool.Query(ctx, `SELECT status, count(*) FROM alert_sources GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{"firing": 0, "resolved": 0, "total": 0}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
		out["total"] += n
	}
	return out, rows.Err()
}

// CountAlerts 只数总数，不取数据。列表要报「因静默隐藏了多少条」时用它，
// 比起把整页数据捞出来再丢弃，只跑一次 count 便宜得多。
func (s *Store) CountAlerts(ctx context.Context, f AlertFilter) (int, error) {
	where, args := alertWhere(f)
	var total int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_sources `+where, args...).Scan(&total)
	return total, err
}

// SuppressibleAlerts 返回所有可能被静默的告警，只填静默判定需要的字段。
//
// 只查 firing：Suppressed 对已恢复的告警直接返回 nil（恢复消息不受静默），
// 所以已恢复的告警永远不进这个集合，查它们纯属浪费。
// labels 是匹配的主体，source/title/severity 用于回填规范化标签
// （见 notificationLabels），少一个就会和投递链路的口径不一致。
func (s *Store) SuppressibleAlerts(ctx context.Context) ([]*Alert, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, source, status, severity, title, labels FROM alert_sources WHERE status='firing'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Alert{}
	for rows.Next() {
		a := &Alert{}
		var labels []byte
		if err := rows.Scan(&a.ID, &a.Source, &a.Status, &a.Severity, &a.Title, &labels); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(labels, &a.Labels)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- forward targets ----

func (s *Store) ListAlertTargets(ctx context.Context, onlyEnabled bool) ([]*AlertTarget, error) {
	q := `SELECT id, name, url, secret, headers, enabled, filter_source, filter_severity, created_at, updated_at FROM alert_forward_targets`
	if onlyEnabled {
		q += ` WHERE enabled = true`
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AlertTarget{}
	for rows.Next() {
		t := &AlertTarget{}
		var headers []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.URL, &t.Secret, &headers, &t.Enabled, &t.FilterSource, &t.FilterSeverity, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(headers, &t.Headers)
		if t.Headers == nil {
			t.Headers = map[string]string{}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetAlertTarget(ctx context.Context, id string) (*AlertTarget, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	t := &AlertTarget{}
	var headers []byte
	err := s.Pool.QueryRow(ctx, `SELECT id, name, url, secret, headers, enabled, filter_source, filter_severity, created_at, updated_at FROM alert_forward_targets WHERE id=$1`, id).
		Scan(&t.ID, &t.Name, &t.URL, &t.Secret, &headers, &t.Enabled, &t.FilterSource, &t.FilterSeverity, &t.CreatedAt, &t.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(headers, &t.Headers)
	if t.Headers == nil {
		t.Headers = map[string]string{}
	}
	return t, nil
}

func (s *Store) CreateAlertTarget(ctx context.Context, t *AlertTarget) (*AlertTarget, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `INSERT INTO alert_forward_targets(name, url, secret, headers, enabled, filter_source, filter_severity)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, t.Name, t.URL, t.Secret, jsonb(t.Headers), t.Enabled, t.FilterSource, t.FilterSeverity).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GetAlertTarget(ctx, id)
}

func (s *Store) UpdateAlertTarget(ctx context.Context, t *AlertTarget) (*AlertTarget, error) {
	if !isUUID(t.ID) {
		return nil, ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `UPDATE alert_forward_targets SET name=$2, url=$3, secret=$4, headers=$5, enabled=$6,
		filter_source=$7, filter_severity=$8, updated_at=now() WHERE id=$1 AND updated_at=$9`,
		t.ID, t.Name, t.URL, t.Secret, jsonb(t.Headers), t.Enabled, t.FilterSource, t.FilterSeverity, t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrConflict
	}
	return s.GetAlertTarget(ctx, t.ID)
}

func (s *Store) DeleteAlertTarget(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM alert_forward_targets WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) InsertForwardLog(ctx context.Context, targetID string, alertID *string, event, status string, httpStatus int, errMsg string) {
	_, _ = s.Pool.Exec(ctx, `INSERT INTO alert_forward_logs(target_id, alert_id, event, status, http_status, error)
		VALUES ($1,$2,$3,$4,$5,$6)`, targetID, alertID, event, status, httpStatus, errMsg)
}

func (s *Store) ListForwardLogs(ctx context.Context, limit int) ([]*ForwardLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Pool.Query(ctx, `SELECT l.id, COALESCE(l.target_id::text,''), COALESCE(t.name,l.recipient), l.alert_id, l.event, l.status, l.http_status, l.error, l.created_at
		FROM alert_forward_logs l LEFT JOIN alert_forward_targets t ON t.id = l.target_id
		ORDER BY l.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ForwardLog{}
	for rows.Next() {
		l := &ForwardLog{}
		if err := rows.Scan(&l.ID, &l.TargetID, &l.TargetName, &l.AlertID, &l.Event, &l.Status, &l.HTTPStatus, &l.Error, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PruneAlerts 删除截止时间之前的告警与转发日志：告警按最后出现时间判断，仍在触发的告警不会被误删。
// 返回删除的告警数与转发日志数，两个删除在同一事务中完成。
func (s *Store) PruneAlerts(ctx context.Context, before time.Time) (alerts, forwardLogs int64, err error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `DELETE FROM alert_inbox WHERE created_at < $1`, before); err != nil {
		return 0, 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM alert_forward_logs WHERE created_at < $1`, before)
	if err != nil {
		return 0, 0, err
	}
	forwardLogs = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `DELETE FROM alert_sources WHERE last_seen_at < $1 AND NOT (source='prometheus' AND status='firing')`, before)
	if err != nil {
		return 0, 0, err
	}
	alerts = tag.RowsAffected()
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return alerts, forwardLogs, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
