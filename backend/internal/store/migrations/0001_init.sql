-- 0001_init.sql — OpsHub v1 初始表结构
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS users (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS clusters (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name           TEXT NOT NULL UNIQUE,
    server         TEXT NOT NULL DEFAULT '',
    version        TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'unknown',
    node_count     INT  NOT NULL DEFAULT 0,
    note           TEXT NOT NULL DEFAULT '',
    current_context TEXT NOT NULL DEFAULT '',
    kubeconfig_enc BYTEA NOT NULL,
    kubeconfig_fp  TEXT NOT NULL DEFAULT '',
    last_seen_at   TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS alert_sources (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source         TEXT NOT NULL,
    fingerprint    TEXT NOT NULL,
    status         TEXT NOT NULL DEFAULT 'firing',
    severity       TEXT NOT NULL DEFAULT 'warning',
    title          TEXT NOT NULL DEFAULT '',
    summary        TEXT NOT NULL DEFAULT '',
    labels         JSONB NOT NULL DEFAULT '{}'::jsonb,
    annotations    JSONB NOT NULL DEFAULT '{}'::jsonb,
    starts_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    ends_at        TIMESTAMPTZ,
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    received_count INT NOT NULL DEFAULT 1,
    raw            JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, fingerprint)
);
CREATE INDEX IF NOT EXISTS idx_alert_sources_status ON alert_sources (status);
CREATE INDEX IF NOT EXISTS idx_alert_sources_last_seen ON alert_sources (last_seen_at DESC);

CREATE TABLE IF NOT EXISTS alert_forward_targets (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name            TEXT NOT NULL,
    url             TEXT NOT NULL,
    secret          TEXT NOT NULL DEFAULT '',
    headers         JSONB NOT NULL DEFAULT '{}'::jsonb,
    enabled         BOOLEAN NOT NULL DEFAULT true,
    filter_source   TEXT NOT NULL DEFAULT '',
    filter_severity TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS alert_forward_logs (
    id          BIGSERIAL PRIMARY KEY,
    target_id   UUID NOT NULL REFERENCES alert_forward_targets(id) ON DELETE CASCADE,
    alert_id    UUID,
    event       TEXT NOT NULL DEFAULT 'alert',
    status      TEXT NOT NULL,
    http_status INT  NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_alert_forward_logs_created ON alert_forward_logs (created_at DESC);

CREATE TABLE IF NOT EXISTS grafana_instances (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name          TEXT NOT NULL UNIQUE,
    base_url      TEXT NOT NULL,
    api_token_enc BYTEA,
    is_default    BOOLEAN NOT NULL DEFAULT false,
    insecure_tls  BOOLEAN NOT NULL DEFAULT false,
    note          TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
