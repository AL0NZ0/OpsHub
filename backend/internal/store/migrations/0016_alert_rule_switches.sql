-- 单条规则的启停开关，独立于 alert_rule_files.groups（用户导入导出的 YAML）。
-- 不写进 YAML 的原因：Prometheus 规则文件解析是严格的，多一个字段就被 promtool 拒绝；
-- 且开关属于运行时状态，跟着 YAML 往返会被用户的编辑冲掉。
-- 不做成「有行即启用」而是显式 enabled 列：保留 updated_at 作为审计痕迹，也方便以后加停用原因。
-- 新规则默认启用，所以只对被显式关闭的规则写行，规则新增无需同步。
CREATE TABLE alert_rule_switches (
    file_id UUID NOT NULL REFERENCES alert_rule_files(id) ON DELETE CASCADE,
    group_name TEXT NOT NULL,
    alert_name TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY(file_id, group_name, alert_name)
);