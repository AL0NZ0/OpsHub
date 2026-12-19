package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AuditLog 一条审计事件。Detail 仅保存脱敏后的摘要。
type AuditLog struct {
	ID         int64          `json:"id"`
	ActorID    string         `json:"actorId"`
	ActorName  string         `json:"actorName"`
	ActorRole  string         `json:"actorRole"`
	Action     string         `json:"action"`
	Module     string         `json:"module"`
	TargetType string         `json:"targetType"`
	TargetID   string         `json:"targetId"`
	TargetName string         `json:"targetName"`
	Method     string         `json:"method"`
	Path       string         `json:"path"`
	StatusCode int            `json:"statusCode"`
	Result     string         `json:"result"`
	Detail     map[string]any `json:"detail"`
	IP         string         `json:"ip"`
	UserAgent  string         `json:"userAgent"`
	DurationMs int            `json:"durationMs"`
	CreatedAt  time.Time      `json:"createdAt"`
}

func (s *Store) InsertAudit(ctx context.Context, a *AuditLog) error {
	detail := "{}"
	if len(a.Detail) > 0 {
		if b, err := json.Marshal(a.Detail); err == nil {
			detail = string(b)
		}
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO audit_logs
		(actor_id, actor_name, actor_role, action, module, target_type, target_id, target_name, method, path, status_code, result, detail, ip, user_agent, duration_ms)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,$15,$16)`,
		a.ActorID, a.ActorName, a.ActorRole, a.Action, a.Module, a.TargetType, a.TargetID, a.TargetName,
		a.Method, a.Path, a.StatusCode, a.Result, detail, a.IP, truncateStr(a.UserAgent, 300), a.DurationMs)
	return err
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

type AuditFilter struct {
	Actor    string
	Module   string
	Result   string
	Action   string
	Keyword  string
	From     *time.Time
	To       *time.Time
	Page     int
	PageSize int
}

func (f AuditFilter) where() (string, []any) {
	conds := []string{"1=1"}
	var args []any
	add := func(sql string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(sql, len(args)))
	}
	if f.Actor != "" {
		add("actor_name = $%d", f.Actor)
	}
	if f.Module != "" {
		add("module = $%d", f.Module)
	}
	if f.Result != "" {
		add("result = $%d", f.Result)
	}
	if f.Action != "" {
		add("action ILIKE $%d", "%"+f.Action+"%")
	}
	if f.Keyword != "" {
		add("(actor_name ILIKE $%[1]d OR action ILIKE $%[1]d OR module ILIKE $%[1]d OR target_name ILIKE $%[1]d OR target_id ILIKE $%[1]d OR ip ILIKE $%[1]d OR detail::text ILIKE $%[1]d)", "%"+f.Keyword+"%")
	}
	if f.From != nil {
		add("created_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("created_at <= $%d", *f.To)
	}
	return strings.Join(conds, " AND "), args
}

func (s *Store) ListAudit(ctx context.Context, f AuditFilter) ([]*AuditLog, int, error) {
	where, args := f.where()
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 || f.PageSize > 500 {
		f.PageSize = 50
	}
	q := fmt.Sprintf(`SELECT id, actor_id, actor_name, actor_role, action, module, target_type, target_id, target_name,
		method, path, status_code, result, detail, ip, user_agent, duration_ms, created_at
		FROM audit_logs WHERE %s ORDER BY created_at DESC, id DESC LIMIT %d OFFSET %d`,
		where, f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*AuditLog{}
	for rows.Next() {
		a := &AuditLog{}
		var detail []byte
		if err := rows.Scan(&a.ID, &a.ActorID, &a.ActorName, &a.ActorRole, &a.Action, &a.Module, &a.TargetType,
			&a.TargetID, &a.TargetName, &a.Method, &a.Path, &a.StatusCode, &a.Result, &detail, &a.IP, &a.UserAgent,
			&a.DurationMs, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		a.Detail = map[string]any{}
		_ = json.Unmarshal(detail, &a.Detail)
		out = append(out, a)
	}
	return out, total, rows.Err()
}

type AuditTrendPoint struct {
	Date   string `json:"date"`
	Label  string `json:"label"`
	Count  int    `json:"count"`
	Failed int    `json:"failed"`
}

type AuditCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type AuditSummary struct {
	Today       int               `json:"today"`
	TodayFailed int               `json:"todayFailed"`
	TodayDenied int               `json:"todayDenied"`
	Total       int               `json:"total"`
	Trend       []AuditTrendPoint `json:"trend"`
	Modules     []AuditCount      `json:"modules"`
	Actors      []AuditCount      `json:"actors"`
}

func (s *Store) AuditSummary(ctx context.Context) (*AuditSummary, error) {
	sum := &AuditSummary{Trend: []AuditTrendPoint{}, Modules: []AuditCount{}, Actors: []AuditCount{}}
	if err := s.Pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE created_at >= date_trunc('day', now())),
		count(*) FILTER (WHERE created_at >= date_trunc('day', now()) AND result <> 'success'),
		count(*) FILTER (WHERE created_at >= date_trunc('day', now()) AND result = 'denied'),
		count(*) FROM audit_logs`).Scan(&sum.Today, &sum.TodayFailed, &sum.TodayDenied, &sum.Total); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT to_char(d, 'YYYY-MM-DD'), to_char(d, 'MM-DD'), COALESCE(c.cnt,0), COALESCE(c.bad,0)
		FROM generate_series(date_trunc('day', now()) - interval '6 days', date_trunc('day', now()), interval '1 day') d
		LEFT JOIN (
			SELECT date_trunc('day', created_at) AS day, count(*) AS cnt, count(*) FILTER (WHERE result <> 'success') AS bad
			FROM audit_logs WHERE created_at >= date_trunc('day', now()) - interval '6 days' GROUP BY 1
		) c ON c.day = d ORDER BY d`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p AuditTrendPoint
		if err := rows.Scan(&p.Date, &p.Label, &p.Count, &p.Failed); err != nil {
			rows.Close()
			return nil, err
		}
		sum.Trend = append(sum.Trend, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	mrows, err := s.Pool.Query(ctx, `SELECT module, count(*) FROM audit_logs
		WHERE created_at >= now() - interval '30 days' GROUP BY 1 ORDER BY 2 DESC LIMIT 12`)
	if err != nil {
		return nil, err
	}
	for mrows.Next() {
		var m AuditCount
		if err := mrows.Scan(&m.Name, &m.Count); err != nil {
			mrows.Close()
			return nil, err
		}
		sum.Modules = append(sum.Modules, m)
	}
	mrows.Close()
	arows, err := s.Pool.Query(ctx, `SELECT actor_name, count(*) FROM audit_logs
		WHERE actor_name <> '' AND created_at >= now() - interval '30 days' GROUP BY 1 ORDER BY 2 DESC LIMIT 8`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var a AuditCount
		if err := arows.Scan(&a.Name, &a.Count); err != nil {
			arows.Close()
			return nil, err
		}
		sum.Actors = append(sum.Actors, a)
	}
	arows.Close()
	return sum, arows.Err()
}

// PruneAudit 删除 before 之前的审计记录，返回删除条数。
func (s *Store) PruneAudit(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM audit_logs WHERE created_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
