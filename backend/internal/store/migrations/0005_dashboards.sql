-- 0005_dashboards.sql — 自研可视化大盘：保存 Grafana 兼容的 dashboard JSON（导入 / 导出），
-- datasource_id 为看板级默认数据源（为空时前端按面板 datasource 名称自动匹配或回退默认数据源）
CREATE TABLE IF NOT EXISTS dashboards (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    uid           TEXT NOT NULL,
    title         TEXT NOT NULL,
    folder        TEXT NOT NULL DEFAULT '',
    tags          JSONB NOT NULL DEFAULT '[]'::jsonb,
    description   TEXT NOT NULL DEFAULT '',
    datasource_id UUID REFERENCES data_sources(id) ON DELETE SET NULL,
    source        TEXT NOT NULL DEFAULT 'import',
    data          JSONB NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_dashboards_uid ON dashboards(uid);
CREATE INDEX IF NOT EXISTS idx_dashboards_folder ON dashboards(folder);
