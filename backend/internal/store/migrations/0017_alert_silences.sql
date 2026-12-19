-- 告警静默：在一段时间内按标签匹配吞掉通知（告警本身照常入库，只是不发出去）。
-- matchers 用可读的字符串数组（如 severity="critical"）而不是结构化列：
-- 与发送策略的 matchers 语法完全一致，用户能从规则页直接复制过来，接口和日志也好看。
-- 区间用 [starts_at, ends_at)：到点即失效，不需要额外的状态列或清理任务。
-- 创建人只存用户名与 ID：静默过期后用户名可能已被删，仍要能显示「谁静默的」。
-- comment 必填，因为半年后回看「这条告警为什么没人管」时，只有它能解释原因。
CREATE TABLE alert_silences (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    matchers TEXT[] NOT NULL,
    starts_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ends_at TIMESTAMPTZ NOT NULL,
    comment TEXT NOT NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_by_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- 结束时间必须晚于开始时间，否则静默永远不会生效却占着列表。
    CONSTRAINT alert_silences_range CHECK (ends_at > starts_at),
    CONSTRAINT alert_silences_matchers CHECK (cardinality(matchers) BETWEEN 1 AND 32)
);

-- 求值时按「当前时间是否落在区间内」筛选，这是唯一的查询形态。
CREATE INDEX alert_silences_window ON alert_silences(starts_at, ends_at);