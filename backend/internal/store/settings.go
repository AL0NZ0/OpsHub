package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

const SettingAlertRetentionDays = "alert_retention_days"

// GetSetting 读取系统设置；不存在时返回 ok=false。
func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key=$1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// EnsureSetting 仅在键不存在时写入默认值，不覆盖已通过界面修改过的配置。
func (s *Store) EnsureSetting(ctx context.Context, key, value string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO system_settings(key, value) VALUES($1,$2) ON CONFLICT (key) DO NOTHING`, key, value)
	return err
}

// SetSetting 写入或更新系统设置。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO system_settings(key, value, updated_at) VALUES($1,$2,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, key, value)
	return err
}
