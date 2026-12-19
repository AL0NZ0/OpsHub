package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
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

func (s *Store) GetUserAccess(ctx context.Context, id string) (*UserAccess, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	u := &UserAccess{}
	var perms, ids []byte
	err := s.Pool.QueryRow(ctx, `SELECT u.id, u.username, u.password_hash, COALESCE(u.role_id::text,''), COALESCE(r.name,''),
		u.disabled, u.last_login_at, u.created_at, u.updated_at,
		COALESCE(r.description,''), COALESCE(r.builtin,false), COALESCE(r.permissions,'[]'::jsonb),
		COALESCE(r.cluster_scope,'all'), COALESCE(r.cluster_ids,'[]'::jsonb)
		FROM users u LEFT JOIN roles r ON r.id = u.role_id WHERE u.id=$1`, id).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.RoleID, &u.RoleName, &u.Disabled, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt,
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

// UpdateUser 局部更新：roleID 为空不改角色，nil 指针表示不改对应字段。
func (s *Store) UpdateUser(ctx context.Context, id, roleID string, disabled *bool, hash *string) (*User, error) {
	if !isUUID(id) {
		return nil, ErrNotFound
	}
	return scanUser(s.Pool.QueryRow(ctx, `UPDATE users u SET
		role_id = COALESCE((SELECT id FROM roles WHERE id = NULLIF($2::text,'')::uuid), u.role_id),
		disabled = COALESCE($3::bool, u.disabled),
		password_hash = COALESCE($4::text, u.password_hash),
		updated_at = now()
		WHERE u.id=$1
		RETURNING id, username, password_hash, COALESCE(role_id::text,''),
			(SELECT name FROM roles WHERE roles.id = users.role_id), disabled, last_login_at, created_at, updated_at`,
		id, roleID, disabled, hash))
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountActiveAdminsExcept 统计除 excludeID 之外仍启用中的内置 admin 用户数。
func (s *Store) CountActiveAdminsExcept(ctx context.Context, excludeID string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users u JOIN roles r ON r.id = u.role_id
		WHERE r.name='admin' AND r.builtin AND NOT u.disabled AND u.id::text <> $1`, excludeID).Scan(&n)
	return n, err
}

func (s *Store) UpdateLastLogin(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET last_login_at=now() WHERE id=$1`, id)
	return err
}
