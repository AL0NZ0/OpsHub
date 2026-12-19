package store

import (
	"context"
	"time"
)

type GrafanaInstance struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	BaseURL     string    `json:"baseUrl"`
	APITokenEnc []byte    `json:"-"`
	HasToken    bool      `json:"hasToken"`
	IsDefault   bool      `json:"isDefault"`
	InsecureTLS bool      `json:"insecureTls"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

const grafanaCols = `id, name, base_url, api_token_enc, (api_token_enc IS NOT NULL AND length(api_token_enc) > 0), is_default, insecure_tls, note, created_at, updated_at`

func scanGrafana(row interface{ Scan(...any) error }) (*GrafanaInstance, error) {
	g := &GrafanaInstance{}
	err := row.Scan(&g.ID, &g.Name, &g.BaseURL, &g.APITokenEnc, &g.HasToken, &g.IsDefault, &g.InsecureTLS, &g.Note, &g.CreatedAt, &g.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	return g, err
}

func (s *Store) ListGrafana(ctx context.Context) ([]*GrafanaInstance, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+grafanaCols+` FROM grafana_instances ORDER BY is_default DESC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*GrafanaInstance{}
	for rows.Next() {
		g, err := scanGrafana(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetGrafana(ctx context.Context, id string) (*GrafanaInstance, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanGrafana(s.Pool.QueryRow(ctx, `SELECT `+grafanaCols+` FROM grafana_instances WHERE id=$1`, id))
}

func (s *Store) CreateGrafana(ctx context.Context, g *GrafanaInstance) (*GrafanaInstance, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if g.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE grafana_instances SET is_default = false`); err != nil {
			return nil, err
		}
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO grafana_instances(name, base_url, api_token_enc, is_default, insecure_tls, note)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, g.Name, g.BaseURL, g.APITokenEnc, g.IsDefault, g.InsecureTLS, g.Note).Scan(&id); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetGrafana(ctx, id)
}

func (s *Store) UpdateGrafana(ctx context.Context, g *GrafanaInstance, replaceToken bool) (*GrafanaInstance, error) {
	if !isUUID(g.ID) {
		return nil, ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if g.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE grafana_instances SET is_default = false WHERE id <> $1`, g.ID); err != nil {
			return nil, err
		}
	}
	q := `UPDATE grafana_instances SET name=$2, base_url=$3, is_default=$4, insecure_tls=$5, note=$6, updated_at=now()`
	if replaceToken {
		q += `, api_token_enc=$7 WHERE id=$1`
	} else {
		q += ` WHERE id=$1`
	}
	var ct interface{ RowsAffected() int64 }
	if replaceToken {
		c, err := tx.Exec(ctx, q, g.ID, g.Name, g.BaseURL, g.IsDefault, g.InsecureTLS, g.Note, g.APITokenEnc)
		if err != nil {
			return nil, err
		}
		ct = c
	} else {
		c, err := tx.Exec(ctx, q, g.ID, g.Name, g.BaseURL, g.IsDefault, g.InsecureTLS, g.Note)
		if err != nil {
			return nil, err
		}
		ct = c
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetGrafana(ctx, g.ID)
}

func (s *Store) DeleteGrafana(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM grafana_instances WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
