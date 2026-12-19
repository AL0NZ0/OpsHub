-- 主机公钥自动更新痕迹：重装系统后主机密钥会变化，平台在凭据验证通过后可自动轮换，
-- 这里记录轮换次数与最近一次时间，便于审计追溯与识别「反复重装」的机器。
ALTER TABLE ansible_hosts ADD COLUMN IF NOT EXISTS key_rotated_at TIMESTAMPTZ;
ALTER TABLE ansible_hosts ADD COLUMN IF NOT EXISTS key_rotate_count INT NOT NULL DEFAULT 0;