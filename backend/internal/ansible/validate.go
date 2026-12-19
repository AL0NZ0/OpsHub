package ansible

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	"opshub/internal/store"
)

var (
	alias     = regexp.MustCompile(`^[A-Za-z_][a-zA-Z0-9_.-]{0,62}$`)
	group     = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
	user      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$`)
	label     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	tags      = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*(,[a-zA-Z0-9_][a-zA-Z0-9_.-]*)*$`)
	sensitive = regexp.MustCompile(`(?i)(^ansible_|password|passphrase|private_?key|secret|token|^hostvars$|^inventory_hostname$|^groups$)`)
)

func validName(v string) bool {
	return v != "" && utf8.RuneCountInString(v) <= 80 && !strings.ContainsAny(v, "\r\n\x00")
}

func ValidateCredential(v store.Credential, secret, passphrase string) ([]byte, error) {
	if !validName(v.Name) || (v.Kind != "password" && v.Kind != "key") {
		return nil, errors.New("请检查凭据名称和凭据类型")
	}
	if v.ID != "" && secret == "" && passphrase == "" {
		return nil, nil
	}
	if secret == "" || len(secret) > 65536 || len(passphrase) > 4096 {
		return nil, errors.New("请填写有效的凭据内容，私钥上限为 64 KB")
	}
	if v.Kind == "password" {
		if len(secret) > 4096 || strings.ContainsAny(secret, "\x00\r\n") || passphrase != "" || strings.TrimSpace(secret) != secret {
			return nil, errors.New("密码不可含首尾空格、换行或空字符，最长 4096 字节")
		}
		return []byte(secret), nil
	}
	// 口令只参与导入，统一转为 OpenSSH 后由平台密钥加密。
	var raw any
	var err error
	if passphrase == "" {
		raw, err = ssh.ParseRawPrivateKey([]byte(secret))
	} else {
		raw, err = ssh.ParseRawPrivateKeyWithPassphrase([]byte(secret), []byte(passphrase))
	}
	if err != nil {
		return nil, errors.New("无法解析 SSH 私钥，请检查格式与私钥口令")
	}
	block, err := ssh.MarshalPrivateKey(raw, "")
	if err != nil {
		return nil, errors.New("请使用 RSA、ECDSA 或 Ed25519 私钥")
	}
	return pem.EncodeToMemory(block), nil
}

func reserved(name string) bool {
	switch strings.ToLower(name) {
	case "all", "ungrouped", "localhost", "localhost.localdomain":
		return true
	}
	return false
}

func ValidateHost(h *store.Host) error {
	h.Username = strings.TrimSpace(h.Username)
	if !user.MatchString(h.Username) {
		return errors.New("SSH 登录用户需以字母或下划线开头，可含数字、点和短横线，最多 63 字符")
	}
	h.Name = strings.TrimSpace(h.Name)
	h.Address = strings.ToLower(strings.TrimSpace(h.Address))
	h.Group = strings.TrimSpace(h.Group)
	if !alias.MatchString(h.Name) || reserved(h.Name) {
		return errors.New("主机别名需以字母或下划线开头，可含数字、点和短横线，不能使用保留名称")
	}
	if !group.MatchString(h.Group) || reserved(h.Group) || h.Name == h.Group {
		return errors.New("分组使用字母、数字和下划线，不可数字开头或与别名、保留名称相同")
	}
	if h.HostKey = strings.TrimSpace(h.HostKey); h.HostKey != "" {
		key, _, opts, rest, err := ssh.ParseAuthorizedKey([]byte(h.HostKey))
		if err != nil || len(opts) > 0 || len(rest) > 0 || len(h.HostKey) > 8192 || strings.ContainsAny(h.HostKey, "\r\n") {
			return errors.New("请填写单行 OpenSSH 主机公钥，例如 ssh-ed25519 AAAA…")
		}
		h.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	}
	if h.Port < 1 || h.Port > 65535 || len(h.Address) > 253 {
		return errors.New("请检查主机地址和 SSH 端口")
	}
	if ip := net.ParseIP(h.Address); ip != nil {
		h.Address = ip.String()
		return nil
	}
	for _, part := range strings.Split(h.Address, ".") {
		if !label.MatchString(part) {
			return errors.New("请填写 IP 或域名，不含协议、路径和端口")
		}
	}
	return nil
}

func ValidatePlaybook(p store.Playbook) error {
	if !validName(p.Name) || utf8.RuneCountInString(p.Description) > 500 || len(p.Content) > 256<<10 {
		return errors.New("剧本名称限 80 字，说明限 500 字，YAML 限 256 KB")
	}
	var plays []map[string]any
	dec := yaml.NewDecoder(strings.NewReader(p.Content))
	if err := dec.Decode(&plays); err != nil || len(plays) == 0 {
		return errors.New("YAML 格式不正确，顶层需要非空的 Play 列表，请检查缩进和重复字段")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return errors.New("请在一个 YAML 文档中编排多个 Play")
	}
	for i, play := range plays {
		if play == nil || play["hosts"] == nil {
			return fmt.Errorf("第 %d 个 Play 缺少 hosts，建议使用 all", i+1)
		}
		if play["vars_prompt"] != nil {
			return errors.New("非交互执行不支持 vars_prompt，请改用普通变量")
		}
	}
	// 避免将登录信息写进剧本或覆盖界面选定的连接参数。此处不构成代码沙箱。
	if forbidden.MatchString(p.Content) {
		return errors.New("请通过主机清单和凭据库设置 SSH 连接信息，不要在剧本内覆盖连接参数")
	}
	return nil
}

var forbidden = regexp.MustCompile(`(?im)(^|[ \t{,'"])(ansible_(ssh_)?(password|pass|user|host|port|private_key_file|private_key|connection|common_args|extra_args|host_key_checking)|ansible_become_pass(word)?|remote_user|connection|local_action|delegate_to)['"]?\s*:|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

func sensitiveValue(v any) bool {
	switch value := v.(type) {
	case map[string]any:
		for name, item := range value {
			if sensitive.MatchString(name) || sensitiveValue(item) {
				return true
			}
		}
	case []any:
		for _, item := range value {
			if sensitiveValue(item) {
				return true
			}
		}
	case string:
		return strings.Contains(value, "PRIVATE KEY-----")
	}
	return false
}

func ValidateOptions(spec store.JobSpec) error {
	if spec.Forks < 1 || spec.Forks > 20 || spec.Timeout < 10 || spec.Timeout > 7200 {
		return errors.New("并发数范围 1–20，超时范围 10–7200 秒")
	}
	if len(spec.Tags) > 256 || spec.Tags != "" && !tags.MatchString(spec.Tags) {
		return errors.New("请输入英文逗号分隔的标签，如 setup,deploy")
	}
	data, err := json.Marshal(spec.Vars)
	if err != nil || len(data) > 16384 {
		return errors.New("额外变量过大，上限为 16 KB")
	}
	for key, value := range spec.Vars {
		switch key {
		case "ansible_user", "ansible_become_user":
			login, ok := value.(string)
			if !ok || !user.MatchString(login) {
				return errors.New(key + " 必须是有效的登录用户名")
			}
			continue
		case "ansible_become":
			if _, ok := value.(bool); !ok {
				return errors.New("ansible_become 必须为布尔值 true 或 false")
			}
			continue
		}
		if !group.MatchString(key) || sensitive.MatchString(key) || sensitiveValue(value) {
			return errors.New("变量名仅限合法标识符，请勿使用连接、保留或敏感变量")
		}
	}
	return nil
}
