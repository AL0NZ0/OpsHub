-- 0004_data_sources.sql — 统一数据源（当前支持 Prometheus，type/extra 字段为后续 Elasticsearch 等类型预留）
CREATE TABLE IF NOT EXISTS data_sources (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name         TEXT NOT NULL,
    type         TEXT NOT NULL,
    url          TEXT NOT NULL,
    auth_type    TEXT NOT NULL DEFAULT 'none',
    username     TEXT NOT NULL DEFAULT '',
    secret_enc   BYTEA,
    insecure_tls BOOLEAN NOT NULL DEFAULT false,
    is_default   BOOLEAN NOT NULL DEFAULT false,
    note         TEXT NOT NULL DEFAULT '',
    extra        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_data_sources_name ON data_sources(name);
CREATE INDEX IF NOT EXISTS idx_data_sources_type ON data_sources(type);
