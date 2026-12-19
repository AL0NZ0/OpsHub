ALTER TABLE ansible_hosts ADD COLUMN username TEXT NOT NULL DEFAULT '';
-- 多个历史账号时不能推断登录身份，留待管理员逐台确认。
UPDATE ansible_hosts SET username = legacy.login, version = version + 1, updated_at = now()
FROM (SELECT min(username) AS login FROM credentials HAVING count(DISTINCT username) = 1) legacy
WHERE legacy.login ~ '^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$';
