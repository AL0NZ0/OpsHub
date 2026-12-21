-- 老令牌没有版本声明，按 0 处理，升级不要求所有用户重新登录。
ALTER TABLE users ADD COLUMN session_version BIGINT NOT NULL DEFAULT 0;

-- 与密码/禁用状态同一事务生效，旧应用回滚后改密也会推进版本。
CREATE FUNCTION opshub_bump_session_version() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.session_version := OLD.session_version + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER users_bump_session_version
BEFORE UPDATE OF password_hash, disabled ON users
FOR EACH ROW WHEN (
    OLD.password_hash IS DISTINCT FROM NEW.password_hash OR OLD.disabled IS DISTINCT FROM NEW.disabled
)
EXECUTE FUNCTION opshub_bump_session_version();

-- 仅存已退出令牌的签名摘要，兼容升级前未设置 jti 的令牌。
CREATE TABLE revoked_sessions (
    fingerprint BYTEA PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_revoked_sessions_expiry ON revoked_sessions (expires_at);
