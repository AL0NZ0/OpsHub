package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrDashboardExists 表示已有相同 uid 的看板（导入时未选择覆盖）。
var ErrDashboardExists = errors.New("dashboard uid exists")

// Dashboard 是自研可视化大盘：data 保存 Grafana 兼容的 dashboard JSON 本体（不含 __inputs/meta 包装）。
type Dashboard struct {
	ID           string          `json:"id"`
	UID          string          `json:"uid"`
	Title        string          `json:"title"`
	Folder       string          `json:"folder"`
	Tags         []string        `json:"tags"`
	Description  string          `json:"description"`
	DatasourceID *string         `json:"datasourceId"`
	Source       string          `json:"source"`
	Data         json.RawMessage `json:"data,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	UpdatedAt    time.Time       `json:"updatedAt"`
}

const dashboardCols = `id, uid, title, folder, tags, description, COALESCE(datasource_id::text, ''), source, created_at, updated_at`

func scanDashboard(row interface{ Scan(...any) error }, withData bool) (*Dashboard, error) {
	d := &Dashboard{}
	var tagsRaw []byte
	var dsID string
	var dataRaw []byte
	dest := []any{&d.ID, &d.UID, &d.Title, &d.Folder, &tagsRaw, &d.Description, &dsID, &d.Source, &d.CreatedAt, &d.UpdatedAt}
	if withData {
		dest = append(dest, &dataRaw)
	}
	err := row.Scan(dest...)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Tags = []string{}
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &d.Tags)
	}
	if dsID != "" {
		d.DatasourceID = &dsID
	}
	if withData {
		d.Data = json.RawMessage(dataRaw)
	}
	return d, nil
}

func (s *Store) ListDashboards(ctx context.Context) ([]*Dashboard, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+dashboardCols+` FROM dashboards ORDER BY folder ASC, title ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Dashboard{}
	for rows.Next() {
		d, err := scanDashboard(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDashboard(ctx context.Context, id string) (*Dashboard, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanDashboard(s.Pool.QueryRow(ctx, `SELECT `+dashboardCols+`, data FROM dashboards WHERE id=$1`, id), true)
}

func (s *Store) GetDashboardByUID(ctx context.Context, uid string) (*Dashboard, error) {
	if uid == "" {
		return nil, ErrNotFound
	}
	return scanDashboard(s.Pool.QueryRow(ctx, `SELECT `+dashboardCols+`, data FROM dashboards WHERE uid=$1`, uid), true)
}

func (s *Store) CreateDashboard(ctx context.Context, d *Dashboard) (*Dashboard, error) {
	tags, err := json.Marshal(d.Tags)
	if err != nil {
		return nil, err
	}
	var id string
	err = s.Pool.QueryRow(ctx, `INSERT INTO dashboards(uid, title, folder, tags, description, datasource_id, source, data)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,'')::uuid,$7,$8) RETURNING id`,
		d.UID, d.Title, d.Folder, tags, d.Description, dsIDText(d.DatasourceID), d.Source, string(d.Data)).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDashboardExists
		}
		return nil, err
	}
	return s.GetDashboard(ctx, id)
}

func (s *Store) UpdateDashboard(ctx context.Context, d *Dashboard) (*Dashboard, error) {
	if !isUUID(d.ID) {
		return nil, ErrNotFound
	}
	tags, err := json.Marshal(d.Tags)
	if err != nil {
		return nil, err
	}
	ct, err := s.Pool.Exec(ctx, `UPDATE dashboards SET uid=$2, title=$3, folder=$4, tags=$5, description=$6,
		datasource_id=NULLIF($7,'')::uuid, data=$8, updated_at=now() WHERE id=$1`,
		d.ID, d.UID, d.Title, d.Folder, tags, d.Description, dsIDText(d.DatasourceID), string(d.Data))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDashboardExists
		}
		return nil, err
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetDashboard(ctx, d.ID)
}

func (s *Store) DeleteDashboard(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM dashboards WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func dsIDText(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
