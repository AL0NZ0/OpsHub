-- 0003_monitor_pins_global.sql — 监控大盘改为独立页面：指定展板不再按集群隔离，升级为全局列表
CREATE TABLE IF NOT EXISTS monitor_pins (
    grafana_id  UUID NOT NULL REFERENCES grafana_instances(id) ON DELETE CASCADE,
    uid         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    folder      TEXT NOT NULL DEFAULT '',
    sort        INT  NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (grafana_id, uid)
);
CREATE INDEX IF NOT EXISTS idx_monitor_pins_sort ON monitor_pins(sort);

-- 迁移旧按集群指定的展板（同一 Grafana 展板去重，取最早的排序）
INSERT INTO monitor_pins (grafana_id, uid, title, folder, sort, created_at)
SELECT DISTINCT ON (grafana_id, uid) grafana_id, uid, title, folder, sort, created_at
FROM cluster_monitor_pins
ORDER BY grafana_id, uid, sort ASC, created_at ASC
ON CONFLICT (grafana_id, uid) DO NOTHING;

DROP TABLE IF EXISTS cluster_monitor_pins;
