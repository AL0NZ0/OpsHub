-- Ansible 执行任务改为数据库队列，支持多副本部署：
-- worker_id 标记任务所属执行副本，lease_until 为执行租约（心跳续期），
-- cancel_requested 供任意副本发起取消。旧版本遗留的 queued 任务会被新 worker 继续领取。
ALTER TABLE ansible_jobs
    ADD COLUMN IF NOT EXISTS worker_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cancel_requested BOOLEAN NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS ansible_jobs_lease_idx ON ansible_jobs (lease_until) WHERE state = 'running';
