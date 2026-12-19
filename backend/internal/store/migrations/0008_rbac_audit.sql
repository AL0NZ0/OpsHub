-- 0008_rbac_audit.sql — RBAC（角色/细粒度权限/集群范围）与审计日志
CREATE TABLE IF NOT EXISTS roles (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name          TEXT NOT NULL UNIQUE,
    description   TEXT NOT NULL DEFAULT '',
    builtin       BOOLEAN NOT NULL DEFAULT false,
    permissions   JSONB NOT NULL DEFAULT '[]'::jsonb,
    cluster_scope TEXT NOT NULL DEFAULT 'all',
    cluster_ids   JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO roles(name, description, builtin, permissions, cluster_scope, cluster_ids) VALUES
('admin', '系统管理员：拥有全部权限', true, '["*"]'::jsonb, 'all', '[]'::jsonb),
('operator', '运维人员：管理集群与执行运维操作，可查看审计日志', true,
 '["clusters:view","clusters:manage","k8s:view","k8s:operate","k8s:exec","ansible:view","ansible:manage","ansible:run","alerts:view","alerts:manage","dashboards:view","dashboards:manage","datasources:view","datasources:manage","query:view","audit:view"]'::jsonb, 'all', '[]'::jsonb),
('viewer', '只读观察者：查看集群、告警与大盘，不可执行变更', true,
 '["clusters:view","k8s:view","ansible:view","alerts:view","dashboards:view","datasources:view","query:view"]'::jsonb, 'all', '[]'::jsonb)
ON CONFLICT (name) DO NOTHING;

ALTER TABLE users ADD COLUMN IF NOT EXISTS role_id UUID REFERENCES roles(id) ON DELETE RESTRICT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS disabled BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMPTZ;

UPDATE users SET role_id = (SELECT id FROM roles WHERE name = 'admin') WHERE role_id IS NULL;

CREATE TABLE IF NOT EXISTS audit_logs (
    id           BIGSERIAL PRIMARY KEY,
    actor_id     TEXT NOT NULL DEFAULT '',
    actor_name   TEXT NOT NULL DEFAULT '',
    actor_role   TEXT NOT NULL DEFAULT '',
    action       TEXT NOT NULL,
    module       TEXT NOT NULL DEFAULT '',
    target_type  TEXT NOT NULL DEFAULT '',
    target_id    TEXT NOT NULL DEFAULT '',
    target_name  TEXT NOT NULL DEFAULT '',
    method       TEXT NOT NULL DEFAULT '',
    path         TEXT NOT NULL DEFAULT '',
    status_code  INT  NOT NULL DEFAULT 0,
    result       TEXT NOT NULL DEFAULT 'success',
    detail       JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    duration_ms  INT  NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor ON audit_logs (actor_name);
CREATE INDEX IF NOT EXISTS idx_audit_logs_module ON audit_logs (module);
CREATE INDEX IF NOT EXISTS idx_audit_logs_result ON audit_logs (result);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action ON audit_logs (action);
