package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

var ErrNotFound = errors.New("not found")

// 跨副本协调用的 PostgreSQL advisory lock key（固定值，勿随意更改）。
const (
	LockMigrate       int64 = 0x4f5053480001 // 迁移串行化
	LockSeedAdmin     int64 = 0x4f5053480002 // 初始化管理员
	LockClusterProber int64 = 0x4f5053480003 // 集群探活选主
	LockAuditPruner   int64 = 0x4f5053480004 // 审计日志清理选主
	LockAlertPruner   int64 = 0x4f5053480005 // 过期告警清理选主
	LockAdminChanges  int64 = 0x4f5053480006 // 串行化可能影响管理员数量的变更
	LockAnsibleQueue  int64 = 0x4f5053480007 // Ansible 入队串行化
	LockDefaultSource int64 = 0x4f5053480008 // 仅切换默认数据源时使用
)

type Store struct {
	Pool *pgxpool.Pool
}

// WithAdvisoryLock 在专用连接上持有会话级 advisory lock 执行 fn，多副本同时调用会串行排队。
func (s *Store) WithAdvisoryLock(ctx context.Context, key int64, fn func() error) error {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		return err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, key)
	}()
	return fn()
}

// TryAdvisoryLock 非阻塞尝试获取会话级 advisory lock；获取成功时返回 release，调用方必须调用。
func (s *Store) TryAdvisoryLock(ctx context.Context, key int64) (release func(), ok bool, err error) {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !locked {
		conn.Release()
		return nil, false, nil
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, key)
		conn.Release()
	}, true, nil
}

func Open(ctx context.Context, dbURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return nil, fmt.Errorf("parse db url: %w", err)
	}
	cfg.MaxConns = 16
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	s := &Store{Pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() { s.Pool.Close() }

// migrate 按文件名顺序执行 migrations 下未执行过的 SQL，记录在 schema_migrations。
// 多副本同时启动时通过 advisory lock 串行执行，避免重复建表/重复记录迁移版本。
func (s *Store) migrate(ctx context.Context) error {
	return s.WithAdvisoryLock(ctx, LockMigrate, func() error {
		_, err := s.Pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`)
		if err != nil {
			return err
		}
		entries, err := fs.ReadDir(migrationFS, "migrations")
		if err != nil {
			return err
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			var exists bool
			if err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=$1)`, name).Scan(&exists); err != nil {
				return err
			}
			if exists {
				continue
			}
			sqlBytes, err := migrationFS.ReadFile("migrations/" + name)
			if err != nil {
				return err
			}
			tx, err := s.Pool.Begin(ctx)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
				_ = tx.Rollback(ctx)
				return fmt.Errorf("migration %s: %w", name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, name); err != nil {
				_ = tx.Rollback(ctx)
				return err
			}
			if err := tx.Commit(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// ---- users ----

type User struct {
	ID             string     `json:"id"`
	Username       string     `json:"username"`
	PasswordHash   string     `json:"-"`
	SessionVersion int64      `json:"-"`
	RoleID         string     `json:"roleId"`
	RoleName       string     `json:"roleName,omitempty"`
	Disabled       bool       `json:"disabled"`
	LastLoginAt    *time.Time `json:"lastLoginAt"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

const userCols = `u.id, u.username, u.password_hash, u.session_version, COALESCE(u.role_id::text,''), COALESCE(r.name,''), u.disabled, u.last_login_at, u.created_at, u.updated_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.SessionVersion, &u.RoleID, &u.RoleName, &u.Disabled, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser 创建用户并默认赋予内置 admin 角色（仅用于初始化首个管理员与测试）。
func (s *Store) CreateUser(ctx context.Context, username, hash string) (*User, error) {
	return s.CreateUserWithRole(ctx, username, hash, "")
}

// CreateUserWithRole roleID 为空时回退内置 admin 角色。
func (s *Store) CreateUserWithRole(ctx context.Context, username, hash, roleID string) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role_id)
		VALUES ($1, $2, COALESCE(NULLIF($3::text,'')::uuid, (SELECT id FROM roles WHERE name='admin')))
		RETURNING id, username, password_hash, session_version, COALESCE(role_id::text,''),
			(SELECT name FROM roles WHERE roles.id = users.role_id), disabled, last_login_at, created_at, updated_at`, username, hash, roleID))
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users u LEFT JOIN roles r ON r.id = u.role_id WHERE u.username=$1`, username))
}

func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users u LEFT JOIN roles r ON r.id = u.role_id WHERE u.id=$1`, id))
}

// 校验旧密码与生成新散列之间可能发生管理员重置，禁止覆盖较新的密码。
func (s *Store) UpdatePassword(ctx context.Context, id, hash string, version int64) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE users SET password_hash=$2, updated_at=now()
		WHERE id=$1 AND NOT disabled AND session_version=$3`, id, hash, version)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---- clusters ----

type Cluster struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Server         string     `json:"server"`
	Version        string     `json:"version"`
	Status         string     `json:"status"`
	NodeCount      int        `json:"nodeCount"`
	Note           string     `json:"note"`
	CurrentContext string     `json:"currentContext"`
	KubeconfigEnc  []byte     `json:"-"`
	KubeconfigFP   string     `json:"kubeconfigFp"`
	LastSeenAt     *time.Time `json:"lastSeenAt"`
	// 跳板机：apiserver 不可直连时，先连到 JumpHostID 的主机再转发。留空表示直连。
	JumpHostID       *string   `json:"jumpHostId,omitempty"`
	JumpCredentialID *string   `json:"jumpCredentialId,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

const clusterCols = `id, name, server, version, status, node_count, note, current_context, kubeconfig_enc, kubeconfig_fp, last_seen_at, jump_host_id, jump_credential_id, created_at, updated_at`

func scanCluster(row interface{ Scan(...any) error }) (*Cluster, error) {
	c := &Cluster{}
	err := row.Scan(&c.ID, &c.Name, &c.Server, &c.Version, &c.Status, &c.NodeCount, &c.Note, &c.CurrentContext,
		&c.KubeconfigEnc, &c.KubeconfigFP, &c.LastSeenAt, &c.JumpHostID, &c.JumpCredentialID, &c.CreatedAt, &c.UpdatedAt)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	return c, err
}

func (s *Store) ListClusters(ctx context.Context) ([]*Cluster, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+clusterCols+` FROM clusters ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Cluster{}
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetCluster(ctx context.Context, id string) (*Cluster, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanCluster(s.Pool.QueryRow(ctx, `SELECT `+clusterCols+` FROM clusters WHERE id=$1`, id))
}

func (s *Store) CreateCluster(ctx context.Context, c *Cluster) (*Cluster, error) {
	return scanCluster(s.Pool.QueryRow(ctx, `INSERT INTO clusters
		(name, server, version, status, node_count, note, current_context, kubeconfig_enc, kubeconfig_fp, last_seen_at, jump_host_id, jump_credential_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING `+clusterCols,
		c.Name, c.Server, c.Version, c.Status, c.NodeCount, c.Note, c.CurrentContext, c.KubeconfigEnc, c.KubeconfigFP, c.LastSeenAt, c.JumpHostID, c.JumpCredentialID))
}

func (s *Store) UpdateCluster(ctx context.Context, c *Cluster) (*Cluster, error) {
	return scanCluster(s.Pool.QueryRow(ctx, `UPDATE clusters SET name=$2, note=$3, server=$4, version=$5, status=$6,
		node_count=$7, current_context=$8, kubeconfig_enc=$9, kubeconfig_fp=$10, last_seen_at=$11,
		jump_host_id=$12, jump_credential_id=$13, updated_at=now()
		WHERE id=$1 RETURNING `+clusterCols,
		c.ID, c.Name, c.Note, c.Server, c.Version, c.Status, c.NodeCount, c.CurrentContext,
		c.KubeconfigEnc, c.KubeconfigFP, c.LastSeenAt, c.JumpHostID, c.JumpCredentialID))
}

// 仅在探活开始后未被编辑或其它探活更新时写入，防止迟到的结果覆盖新配置。
func (s *Store) UpdateClusterStatus(ctx context.Context, c *Cluster) error {
	_, err := s.Pool.Exec(ctx, `UPDATE clusters SET status=$2, version=$3,
		node_count=$4, last_seen_at=$5, updated_at=now() WHERE id=$1 AND updated_at=$6`,
		c.ID, c.Status, c.Version, c.NodeCount, c.LastSeenAt, c.UpdatedAt)
	return err
}

func (s *Store) DeleteCluster(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	ct, err := s.Pool.Exec(ctx, `DELETE FROM clusters WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}
