package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config 全部来自环境变量，未设置时给出单机可用的默认值。
type Config struct {
	Addr                 string
	DBURL                string
	DataDir              string
	EncryptKey           []byte // 32 bytes AES-256
	JWTSecret            []byte
	AdminUsername        string
	AdminPassword        string // 为空时首次初始化管理员随机生成并打印一次
	WebhookToken         string
	StaticDir            string
	CORSOrigins          []string
	AnsiblePlaybook      string
	AnsibleKnownHosts    string
	AnsibleWorkers       int      // 每个副本并发执行的 Ansible 任务数
	AlertRetentionDays   int      // 告警与转发日志保留天数默认值（首次初始化系统设置用）
	RequireSharedSecrets bool     // 多副本部署：强制从环境变量提供共享密钥
	CookieSecure         bool     // HTTPS 部署时 Cookie 加 Secure
	TrustedProxies       []string // 可信反向代理 CIDR；空表示不信任代理头
}

func Load() (*Config, error) {
	c := &Config{
		Addr:                 env("OPSHUB_ADDR", ":18080"),
		DBURL:                env("OPSHUB_DB_URL", "postgres://opshub:opshub_dev_pwd@127.0.0.1:5432/opshub?sslmode=disable"),
		DataDir:              env("OPSHUB_DATA_DIR", "./.data"),
		AdminUsername:        env("OPSHUB_ADMIN_USERNAME", "admin"),
		AdminPassword:        os.Getenv("OPSHUB_ADMIN_PASSWORD"),
		WebhookToken:         os.Getenv("OPSHUB_WEBHOOK_TOKEN"),
		AnsiblePlaybook:      os.Getenv("OPSHUB_ANSIBLE_PLAYBOOK"),
		AnsibleKnownHosts:    os.Getenv("OPSHUB_ANSIBLE_KNOWN_HOSTS"),
		StaticDir:            env("OPSHUB_STATIC_DIR", "../frontend/dist"),
		RequireSharedSecrets: envBool("OPSHUB_REQUIRE_SHARED_SECRETS"),
		CookieSecure:         envBool("OPSHUB_COOKIE_SECURE"),
	}
	c.AnsibleWorkers = envInt("OPSHUB_ANSIBLE_WORKERS", 2)
	if c.AnsibleWorkers < 1 {
		c.AnsibleWorkers = 1
	}
	if c.AnsibleWorkers > 16 {
		c.AnsibleWorkers = 16
	}
	// 告警保留天数默认 30 天；仅用于首次初始化，之后以平台「系统设置」中的值为准。
	c.AlertRetentionDays = envInt("OPSHUB_ALERT_RETENTION_DAYS", 30)
	if c.AlertRetentionDays < 1 {
		c.AlertRetentionDays = 1
	}
	if c.AlertRetentionDays > 3650 {
		c.AlertRetentionDays = 3650
	}
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return nil, err
	}
	encEnv := os.Getenv("OPSHUB_ENCRYPT_KEY")
	jwtEnv := os.Getenv("OPSHUB_JWT_SECRET")
	if c.RequireSharedSecrets && (encEnv == "" || jwtEnv == "") {
		return nil, errors.New("已设置 OPSHUB_REQUIRE_SHARED_SECRETS，必须同时通过环境变量提供 OPSHUB_ENCRYPT_KEY 与 OPSHUB_JWT_SECRET（多副本共享同一组密钥）")
	}
	if encEnv == "" || jwtEnv == "" {
		log.Printf("提示：未同时显式配置 OPSHUB_ENCRYPT_KEY 与 OPSHUB_JWT_SECRET，缺失项将读取/生成 %s 下的本地密钥文件；多副本部署请改用环境变量提供同一组共享密钥", c.DataDir)
	}
	// 加密密钥：env 优先（hex 64 位或任意口令派生），否则落地到 data 目录复用
	key, err := loadOrCreateSecret(c.DataDir, "encrypt.key", encEnv, 32)
	if err != nil {
		return nil, err
	}
	c.EncryptKey = key
	jwt, err := loadOrCreateSecret(c.DataDir, "jwt.key", jwtEnv, 32)
	if err != nil {
		return nil, err
	}
	c.JWTSecret = jwt
	if origins := os.Getenv("OPSHUB_CORS_ORIGINS"); origins != "" {
		for _, o := range strings.Split(origins, ",") {
			if o = strings.TrimSpace(o); o != "" {
				c.CORSOrigins = append(c.CORSOrigins, o)
			}
		}
	}
	if proxies := strings.TrimSpace(os.Getenv("OPSHUB_TRUSTED_PROXIES")); proxies != "" {
		for _, p := range strings.Split(proxies, ",") {
			if p = strings.TrimSpace(p); p != "" {
				c.TrustedProxies = append(c.TrustedProxies, p)
			}
		}
	}
	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envBool(k string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func envInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// loadOrCreateSecret 返回固定 32 字节密钥：显式值按 sha256 派生，否则读取/生成 key 文件。
func loadOrCreateSecret(dir, name, explicit string, size int) ([]byte, error) {
	if explicit != "" {
		if b, err := hex.DecodeString(explicit); err == nil && len(b) == size {
			return b, nil
		}
		return deriveKey(explicit), nil
	}
	p := filepath.Join(dir, name)
	if b, err := os.ReadFile(p); err == nil && len(b) >= size {
		return b[:size], nil
	}
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return nil, err
	}
	return b, nil
}
