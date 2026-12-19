-- 一份规则文件绑定一个 Prometheus 数据源；仅配置变化才更新 updated_at。
CREATE TABLE alert_rule_files (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    datasource_id UUID NOT NULL REFERENCES data_sources(id) ON DELETE RESTRICT,
    enabled BOOLEAN NOT NULL DEFAULT false,
    groups JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 每条规则的独立进度。instances 保留 pending/firing 起点及恢复计时，跨进程重启延续。
CREATE TABLE alert_rule_checks (
    file_id UUID NOT NULL REFERENCES alert_rule_files(id) ON DELETE CASCADE,
    group_name TEXT NOT NULL,
    alert_name TEXT NOT NULL,
    spec JSONB NOT NULL,
    next_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_evaluated_at TIMESTAMPTZ,
    error TEXT NOT NULL DEFAULT '',
    pending INTEGER NOT NULL DEFAULT 0,
    firing INTEGER NOT NULL DEFAULT 0,
    instances JSONB NOT NULL DEFAULT '[]',
    PRIMARY KEY(file_id, group_name, alert_name)
);
CREATE INDEX alert_rule_checks_due ON alert_rule_checks(next_at);

-- 状态转移和待投递事件同事务写入。删除规则文件后仍需把最后一次恢复送到告警中心。
CREATE TABLE alert_rule_events (
    id BIGSERIAL PRIMARY KEY,
    payload JSONB NOT NULL
);
