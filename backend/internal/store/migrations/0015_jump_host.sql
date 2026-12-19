-- 跳板机：目标主机 / k8s 集群可以声明「先连到这里，再由它转发」。
--
-- 设计取向：跳板机不新增一套资源，直接复用主机清单。地址、登录用户、公钥固定、
-- 凭据和审计都是现成的，跳板机本身就是一台普通受管主机，可以被多台机器复用。
-- 跳板凭据允许独立于主机凭据（跳板机与目标机的登录账号通常不同）。
--
-- 不建立外键到 ansible_hosts：主机被删除时不应连带删除目标机配置，而是在应用层
-- 解析跳板链时判定「跳板机已不存在」并明确报错，避免级联删除造成静默丢失。
ALTER TABLE ansible_hosts ADD COLUMN IF NOT EXISTS jump_host_id UUID;
ALTER TABLE ansible_hosts ADD COLUMN IF NOT EXISTS jump_credential_id UUID;
ALTER TABLE clusters ADD COLUMN IF NOT EXISTS jump_host_id UUID;
ALTER TABLE clusters ADD COLUMN IF NOT EXISTS jump_credential_id UUID;

CREATE INDEX IF NOT EXISTS ansible_hosts_jump_idx ON ansible_hosts (jump_host_id) WHERE jump_host_id IS NOT NULL;