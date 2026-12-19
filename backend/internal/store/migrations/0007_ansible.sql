CREATE TABLE credentials (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    username TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('key','password')),
    secret_enc BYTEA NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE ansible_hosts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    address TEXT NOT NULL,
    port INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    group_name TEXT NOT NULL,
    host_key TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT true,
    version INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (address, port)
);
CREATE TABLE ansible_playbooks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    content TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 历史保留当时的目标和剧本，凭据只快照名称、类型、用户名和版本。
CREATE TABLE ansible_jobs (
    id BIGSERIAL PRIMARY KEY,
    operator TEXT NOT NULL,
    spec JSONB NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued','running','success','failed','cancelled','timeout')),
    report JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
CREATE INDEX ansible_jobs_state_idx ON ansible_jobs (state,id DESC);
