package api

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/ssh"
)

// Only fixed diagnostic codes go into the audit log. Never return a raw
// sshd disconnect message, banner, algorithm list or credential.
type sshFailure struct {
	code    string
	message string
}

func (e *sshFailure) Error() string { return e.message }

func (s *Server) connectSSH(c *gin.Context, ctx context.Context, t *remoteTarget) (*ssh.Client, error) {
	client, err := s.dialHost(ctx, t)
	if detail, ok := c.Get("audit_detail"); ok {
		if d, ok := detail.(map[string]any); ok {
			if err != nil {
				var issue *sshFailure
				if errors.As(err, &issue) {
					d["sshError"] = issue.code
				}
			}
// 主机公钥被自动轮换时留痕，便于事后追溯「谁在什么时候认可了新机器」。
		if t.rotatedFingerprint != "" {
			d["hostKeyRotated"] = true
			d["hostKeyFingerprint"] = t.rotatedFingerprint
		}
		// 跳板机公钥被自动轮换同样留痕，避免「换了公钥没人知道」。
		if len(t.jumpRotated) > 0 {
			d["jumpHostKeyRotated"] = t.jumpRotated
		}
		}
	}
	return client, err
}

// Observe negotiation without changing the selected authentication method.
type authObservation struct {
	method                      string
	offered, attempted, partial bool
}

func (o *authObservation) observe(state *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
	o.offered = o.offered || slices.Contains(state.AllowedMethods, o.method)
	o.attempted = slices.Contains(state.TriedMethods, o.method)
	o.partial = len(state.PartialSuccessMethods) > 0
	return nil, nil
}

func (o authObservation) failure(err error) *sshFailure {
	var negotiation *ssh.AlgorithmNegotiationError
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &negotiation):
		switch negotiation.What {
		case "public key signature algorithm":
			return &sshFailure{"signature_algorithm", "SSH 登录密钥的签名算法与服务端不兼容，请核对 sshd 支持的签名算法"}
		case "host key":
			return &sshFailure{"host_key_algorithm", "SSH 主机密钥算法不兼容，请检查服务端 HostKey 配置"}
		case "key exchange":
			return &sshFailure{"key_exchange", "SSH 密钥交换算法不兼容，请核对服务端 KexAlgorithms 配置"}
		default:
			return &sshFailure{"negotiation", "SSH 加密或完整性算法不兼容，请检查 sshd 配置"}
		}
	case errors.As(err, &dnsErr):
		return &sshFailure{"dns", "主机名解析失败，请核对主机地址和 DNS"}
	case errors.Is(err, syscall.ECONNREFUSED):
		return &sshFailure{"refused", "SSH 连接被拒绝，请核对端口和 sshd 监听状态"}
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return &sshFailure{"unreachable", "SSH 目标不可达，请核对网络路由"}
	case errors.Is(err, context.Canceled):
		return &sshFailure{"canceled", "SSH 连接已取消"}
	case errors.As(err, &netErr) && netErr.Timeout():
		return &sshFailure{"timeout", "SSH 连接或握手超时，请检查网络和 sshd 响应"}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return &sshFailure{"disconnected", "SSH 会话建立前连接已中断，请检查服务端连接限制和 sshd 日志"}
	}
	// x/crypto/ssh wraps an untyped error when all offered methods are exhausted.
	reason := strings.TrimPrefix(err.Error(), "ssh: handshake failed: ")
	switch {
	case strings.HasPrefix(reason, "ssh: no common public key signature algorithm"):
		return &sshFailure{"signature_algorithm", "SSH 登录密钥的签名算法与服务端不兼容，请核对 sshd 支持的签名算法"}
	case strings.HasPrefix(reason, "ssh: disconnect"):
		return &sshFailure{"disconnected", "服务端主动断开了 SSH 连接，请检查 sshd 日志和访问策略"}
	case !strings.HasPrefix(reason, "ssh: unable to authenticate,"):
		return &sshFailure{"handshake", "SSH 握手未完成，请确认端口提供 SSH 服务并核对 sshd 日志"}
	case o.partial:
		return &sshFailure{"additional_auth", "服务端要求追加认证，当前单一凭据无法完成登录"}
	case !o.offered && o.method == "publickey":
		return &sshFailure{"key_unavailable", "服务端未对该用户提供公钥认证，请检查登录账号和 sshd 认证策略"}
	case !o.offered:
		return &sshFailure{"password_unavailable", "服务端未对该用户提供密码认证，请核对认证方式或选择已授权的私钥"}
	case o.attempted && o.method == "publickey":
		return &sshFailure{"key_rejected", "服务端拒绝了该用户的登录公钥。请核对登录用户、对应的 authorized_keys 及文件权限"}
	case o.attempted:
		return &sshFailure{"password_rejected", "服务端拒绝了密码认证，请核对登录用户、密码及账号状态"}
	default:
		return &sshFailure{"authentication", "SSH 用户认证未完成，请核对 sshd 日志"}
	}
}
