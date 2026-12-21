package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// DataSource 是统一数据源模型：type 区分 prometheus / elasticsearch，
// 通用字段覆盖地址与认证，类型特有的选项放在 Extra（JSONB）里。
type DataSource struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	URL         string         `json:"url"`
	AuthType    string         `json:"authType"`
	Username    string         `json:"username"`
	SecretEnc   []byte         `json:"-"`
	HasSecret   bool           `json:"hasSecret"`
	InsecureTLS bool           `json:"insecureTls"`
	IsDefault   bool           `json:"isDefault"`
	Note        string         `json:"note"`
	Extra       map[string]any `json:"extra"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
}

const dataSourceCols = `id, name, type, url, auth_type, username, secret_enc, (secret_enc IS NOT NULL AND length(secret_enc) > 0), insecure_tls, is_default, note, extra, created_at, updated_at`

func scanDataSource(row interface{ Scan(...any) error }) (*DataSource, error) {
	d := &DataSource{}
	var extraRaw []byte
	err := row.Scan(&d.ID, &d.Name, &d.Type, &d.URL, &d.AuthType, &d.Username, &d.SecretEnc, &d.HasSecret, &d.InsecureTLS, &d.IsDefault, &d.Note, &extraRaw, &d.CreatedAt, &d.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Extra = map[string]any{}
	if len(extraRaw) > 0 {
		_ = json.Unmarshal(extraRaw, &d.Extra)
	}
	return d, nil
}

func (s *Store) ListDataSources(ctx context.Context) ([]*DataSource, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+dataSourceCols+` FROM data_sources ORDER BY is_default DESC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*DataSource{}
	for rows.Next() {
		d, err := scanDataSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDataSource(ctx context.Context, id string) (*DataSource, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanDataSource(s.Pool.QueryRow(ctx, `SELECT `+dataSourceCols+` FROM data_sources WHERE id=$1`, id))
}

// 串行化默认源切换（含首次设置），并让仍在编辑旧默认源的客户端收到版本冲突。
func clearOldDefault(ctx context.Context, tx pgx.Tx, keep string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, LockDefaultSource); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE data_sources SET is_default=false, updated_at=clock_timestamp()
        WHERE is_default AND id::text <> $1`, keep)
	return err
}

func (s *Store) CreateDataSource(ctx context.Context, d *DataSource) (*DataSource, error) {
	extra, err := json.Marshal(d.Extra)
	if err != nil {
		return nil, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if d.IsDefault {
		if err := clearOldDefault(ctx, tx, ""); err != nil {
			return nil, err
		}
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO data_sources(name, type, url, auth_type, username, secret_enc, insecure_tls, is_default, note, extra)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		d.Name, d.Type, d.URL, d.AuthType, d.Username, d.SecretEnc, d.InsecureTLS, d.IsDefault, d.Note, extra).Scan(&id); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetDataSource(ctx, id)
}

func (s *Store) UpdateDataSource(ctx context.Context, d *DataSource, replaceSecret bool) (*DataSource, error) {
	if !isUUID(d.ID) {
		return nil, ErrNotFound
	}
	extra, err := json.Marshal(d.Extra)
	if err != nil {
		return nil, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if d.IsDefault {
		if err := clearOldDefault(ctx, tx, d.ID); err != nil {
			return nil, err
		}
	}
	q := `UPDATE data_sources SET name=$2, type=$3, url=$4, auth_type=$5, username=$6, insecure_tls=$7, is_default=$8, note=$9, extra=$10, updated_at=now()`
	args := []any{d.ID, d.Name, d.Type, d.URL, d.AuthType, d.Username, d.InsecureTLS, d.IsDefault, d.Note, extra}
	// 地址与密钥必须基于同一版本，避免并发修改时把新密钥带回旧地址。
	q += `, secret_enc=CASE WHEN $11 THEN $12 ELSE secret_enc END WHERE id=$1 AND updated_at=$13`
	args = append(args, replaceSecret, d.SecretEnc, d.UpdatedAt)
	ct, err := tx.Exec(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetDataSource(ctx, d.ID)
}

func (s *Store) DeleteDataSource(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM data_sources WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
