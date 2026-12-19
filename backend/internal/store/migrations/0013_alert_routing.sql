-- Single versioned, encrypted routing document. Setting it up is opt-in.
CREATE TABLE alert_routing (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 version bigint NOT NULL DEFAULT 0,
 enabled boolean NOT NULL DEFAULT false,
 config_enc bytea,
 updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO alert_routing DEFAULT VALUES;

-- Per recipient aggregation. Membership points at the latest normalized alert.
CREATE TABLE alert_batches (
 key text PRIMARY KEY,
 receiver text NOT NULL,
 recipient text NOT NULL,
 group_labels jsonb NOT NULL,
 interval_ms bigint NOT NULL,
 repeat_ms bigint NOT NULL,
 last_sent timestamptz,
 due timestamptz NOT NULL
);
CREATE INDEX alert_batches_due ON alert_batches(due);
CREATE TABLE alert_batch_members (
 batch_key text REFERENCES alert_batches(key) ON DELETE CASCADE,
 alert_id uuid REFERENCES alert_sources(id) ON DELETE CASCADE,
 status text NOT NULL,
 notified boolean NOT NULL DEFAULT false,
 PRIMARY KEY (batch_key, alert_id)
);
CREATE INDEX alert_batch_alert ON alert_batch_members(alert_id);

-- Persist the envelope before doing network I/O. No plaintext endpoint URLs.
CREATE TABLE alert_deliveries (
 id bigserial PRIMARY KEY,
 recipient text NOT NULL,
 url_enc bytea NOT NULL,
 event text NOT NULL,
 payload jsonb NOT NULL,
 attempts int NOT NULL DEFAULT 0,
 due timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_deliveries_due ON alert_deliveries(due);
CREATE TABLE alert_inbox (
 id bigserial PRIMARY KEY,
 user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 recipient text NOT NULL,
 event text NOT NULL,
 payload jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 read_at timestamptz
);
CREATE INDEX alert_inbox_user ON alert_inbox(user_id,id DESC);
CREATE INDEX alert_inbox_unread ON alert_inbox(user_id) WHERE read_at IS NULL;
ALTER TABLE alert_forward_logs ALTER COLUMN target_id DROP NOT NULL;
ALTER TABLE alert_forward_logs ADD COLUMN recipient text NOT NULL DEFAULT '';
