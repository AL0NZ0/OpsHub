package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrRoleInUse   = errors.New("role in use")
	ErrRoleBuiltin = errors.New("builtin role is immutable")
	ErrLastAdmin   = errors.New("cannot remove the last active admin")
)

// Role 是一组权限点与集群可见范围（all / selected）。
type Role struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Builtin      bool      `json:"builtin"`
	Permissions  []string  `json:"permissions"`
	ClusterScope string    `json:"clusterScope"`
	ClusterIDs   []string  `json:"clusterIds"`
	UserCount    int       `json:"userCount"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

const roleCols = `r.id, r.name, r.description, r.builtin, r.permissions, r.cluster_scope, r.cluster_ids, r.created_at, r.updated_at`

// RETURNING 子句不能带表别名 r。
const roleColsBare = `id, name, description, builtin, permissions, cluster_scope, cluster_ids, created_at, updated_at`

func mustJSON(v any) string {
	if v == nil {
		v = []string{}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func scanRole(row interface{ Scan(...any) error }, extra ...any) (*Role, error) {
	r := &Role{}
	var perms, ids []byte
	dest := []any{&r.ID, &r.Name, &r.Description, &r.Builtin, &perms, &r.ClusterScope, &ids, &r.CreatedAt, &r.UpdatedAt}
	dest = append(dest, extra...)
	err := row.Scan(dest...)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Permissions = []string{}
	r.ClusterIDs = []string{}
	_ = json.Unmarshal(perms, &r.Permissions)
	_ = json.Unmarshal(ids, &r.ClusterIDs)
	if r.Permissions == nil {
		r.Permissions = []string{}
	}
	if r.ClusterIDs == nil {
		r.ClusterIDs = []string{}
	}
	return r, nil
}

func (s *Store) ListRoles(ctx context.Context) ([]*Role, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+roleCols+`,
		(SELECT count(*) FROM users u WHERE u.role_id = r.id)
		FROM roles r ORDER BY r.builtin DESC, r.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Role{}
	for rows.Next() {
		var n int
		r, err := scanRole(rows, &n)
		if err != nil {
			return nil, err
		}
		r.UserCount = n
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRole(ctx context.Context, id string) (*Role, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanRole(s.Pool.QueryRow(ctx, `SELECT `+roleCols+` FROM roles r WHERE r.id=$1`, id))
}

func (s *Store) CreateRole(ctx context.Context, r *Role) (*Role, error) {
	return scanRole(s.Pool.QueryRow(ctx, `INSERT INTO roles(name, description, permissions, cluster_scope, cluster_ids)
		VALUES ($1,$2,$3::jsonb,$4,$5::jsonb) RETURNING `+roleColsBare,
		r.Name, r.Description, mustJSON(r.Permissions), normalizeScope(r.ClusterScope), mustJSON(r.ClusterIDs)))
}

func (s *Store) UpdateRole(ctx context.Context, r *Role) (*Role, error) {
	return scanRole(s.Pool.QueryRow(ctx, `UPDATE roles SET name=$2, description=$3, permissions=$4::jsonb,
		cluster_scope=$5, cluster_ids=$6::jsonb, updated_at=now() WHERE id=$1 RETURNING `+roleColsBare,
		r.ID, r.Name, r.Description, mustJSON(r.Permissions), normalizeScope(r.ClusterScope), mustJSON(r.ClusterIDs)))
}

// DeleteRole 仅允许删除未被用户使用的自定义角色。
func (s *Store) DeleteRole(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	r, err := s.GetRole(ctx, id)
	if err != nil {
		return err
	}
	if r.Builtin {
		return ErrRoleBuiltin
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM roles r WHERE r.id=$1 AND NOT EXISTS (SELECT 1 FROM users u WHERE u.role_id=r.id)`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRoleInUse
	}
	return nil
}

func normalizeScope(s string) string {
	if s == "selected" {
		return "selected"
	}
	return "all"
}

// UserAccess 是鉴权所需的用户 + 角色快照。
type UserAccess struct {
	User
	Role Role `json:"role"`
}

type Session struct {
	UserID      string
	Version     int64
	Fingerprint [32]byte
	ExpiresAt   time.Time
}

// RevokeSession 跨副本撤销单个令牌。每次顺手清理一小批过期记录，留少量时钟偏差余量。
func (s *Store) RevokeSession(ctx context.Context, session Session) error {
	_, err := s.Pool.Exec(ctx, `WITH prune AS (
		DELETE FROM revoked_sessions WHERE fingerprint IN (
			SELECT fingerprint FROM revoked_sessions WHERE expires_at < now() - interval '5 minutes'
			ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED
		)
	) INSERT INTO revoked_sessions(fingerprint, expires_at) VALUES ($1,$2)
	ON CONFLICT (fingerprint) DO NOTHING`, session.Fingerprint[:], session.ExpiresAt)
	return err
}

// GetSessionAccess 和角色查询共享同一个数据库快照，鉴权不增加往返。
func (s *Store) GetSessionAccess(ctx context.Context, session Session) (*UserAccess, error) {
	if !time.Now().Before(session.ExpiresAt) {
		return nil, ErrNotFound
	}
	return s.getUserAccess(ctx, session.UserID, &session)
}

func (s *Store) GetUserAccess(ctx context.Context, id string) (*UserAccess, error) {
	return s.getUserAccess(ctx, id, nil)
}

func (s *Store) getUserAccess(ctx context.Context, id string, session *Session) (*UserAccess, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	u := &UserAccess{}
	var perms, ids []byte
	query := `SELECT ` + userCols + `,
		COALESCE(r.description,''), COALESCE(r.builtin,false), COALESCE(r.permissions,'[]'::jsonb),
		COALESCE(r.cluster_scope,'all'), COALESCE(r.cluster_ids,'[]'::jsonb)
		FROM users u LEFT JOIN roles r ON r.id = u.role_id WHERE u.id=$1`
	args := []any{id}
	if session != nil {
		query += ` AND NOT u.disabled AND u.session_version=$2 AND NOT EXISTS (
			SELECT FROM revoked_sessions WHERE fingerprint=$3)`
		args = append(args, session.Version, session.Fingerprint[:])
	}
	err := s.Pool.QueryRow(ctx, query, args...).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.SessionVersion, &u.RoleID, &u.RoleName, &u.Disabled, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt,
		&u.Role.Description, &u.Role.Builtin, &perms, &u.Role.ClusterScope, &ids)
	if isNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.Role.ID = u.RoleID
	u.Role.Name = u.RoleName
	u.Role.Permissions = []string{}
	u.Role.ClusterIDs = []string{}
	_ = json.Unmarshal(perms, &u.Role.Permissions)
	_ = json.Unmarshal(ids, &u.Role.ClusterIDs)
	if u.Role.Permissions == nil {
		u.Role.Permissions = []string{}
	}
	if u.Role.ClusterIDs == nil {
		u.Role.ClusterIDs = []string{}
	}
	return u, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+userCols+` FROM users u LEFT JOIN roles r ON r.id = u.role_id ORDER BY u.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// 两个管理员可能同时禁用/删除对方。锁定事务后再检查变更结果，
// 以免两个请求都基于旧快照判断“还有另一个管理员”。
func (s *Store) guardActiveAdmin(ctx context.Context, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, LockAdminChanges); err != nil {
			return err
		}
		if err := change(tx); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users u JOIN roles r ON r.id=u.role_id
			WHERE r.name='admin' AND r.builtin AND NOT u.disabled)`).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrLastAdmin
		}
		return nil
	})
}

// UpdateUser 局部更新：roleID 为空不改角色，nil 指针表示不改对应字段。
func (s *Store) UpdateUser(ctx context.Context, id, roleID string, disabled *bool, hash *string) (*User, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	var user *User
	err := s.guardActiveAdmin(ctx, func(tx pgx.Tx) error {
		var err error
		user, err = scanUser(tx.QueryRow(ctx, `UPDATE users u SET
			role_id = COALESCE(NULLIF($2::text,'')::uuid, u.role_id),
			disabled = COALESCE($3::bool, u.disabled),
			password_hash = COALESCE($4::text, u.password_hash),
			updated_at = now()
			WHERE u.id=$1
			RETURNING id, username, password_hash, session_version, COALESCE(role_id::text,''),
				(SELECT name FROM roles WHERE roles.id = u.role_id), disabled, last_login_at, created_at, updated_at`,
			id, roleID, disabled, hash))
		return err
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	return s.guardActiveAdmin(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) UpdateLastLogin(ctx context.Context, id string, version int64) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE users SET last_login_at=now()
		WHERE id=$1 AND NOT disabled AND session_version=$2`, id, version)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
