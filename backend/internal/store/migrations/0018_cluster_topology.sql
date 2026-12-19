-- 每集群一张服务拓扑。整份配置（手写节点、连线、自动发现范围、节点坐标）存一个 JSONB 文档，
-- 节点数量在几十个量级，拆表没有收益，整份保存还能顺带用 version 做乐观锁。
-- 自动发现的 K8s 节点与关系不入库、每次快照实时计算；positions 按节点 ID 记录坐标，
-- 自动发现的节点被拖动后也能记住位置，集群里对象变化不会冲掉手工布局。
-- 管理员手写的业务节点（网关、知识库、实例等）和连线都在这份文档里，删除集群时级联清理。
CREATE TABLE cluster_topologies (
    cluster_id UUID PRIMARY KEY REFERENCES clusters(id) ON DELETE CASCADE,
    doc        JSONB NOT NULL DEFAULT '{"discovery":{"namespaces":[]},"nodes":[],"edges":[],"positions":{}}'::jsonb,
    version    INT NOT NULL DEFAULT 0,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
