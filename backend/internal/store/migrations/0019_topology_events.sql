-- 拓扑节点状态翻转记录：回答「什么时候开始坏的」「最近抖了几次」。
-- 只在节点生效状态变化时写入（from_status 为空表示首次观测到的基线，不算翻转）。
CREATE TABLE IF NOT EXISTS topology_events (
  id BIGSERIAL PRIMARY KEY,
  cluster_id UUID NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
  node_id TEXT NOT NULL,
  node_name TEXT NOT NULL DEFAULT '',
  from_status TEXT NOT NULL DEFAULT '',
  to_status TEXT NOT NULL,
  at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_topology_events_cluster_at ON topology_events(cluster_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_topology_events_node ON topology_events(cluster_id, node_id, at DESC, id DESC);
