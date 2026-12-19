-- 0002_monitor_pins.sql — 每个集群「已指定展板」列表（监控大盘快捷入口/默认展板）
CREATE TABLE IF NOT EXISTS cluster_monitor_pins (
    cluster_id  UUID NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    grafana_id  UUID NOT NULL REFERENCES grafana_instances(id) ON DELETE CASCADE,
    uid         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    folder      TEXT NOT NULL DEFAULT '',
    sort        INT  NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (cluster_id, grafana_id, uid)
);
CREATE INDEX IF NOT EXISTS idx_cluster_monitor_pins_cluster ON cluster_monitor_pins(cluster_id, sort);
