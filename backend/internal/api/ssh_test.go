package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

// Browser tests receive a real loopback SSH connection, but the PTY only echoes
// bytes. SFTP uses an in-memory filesystem. No OS commands or real files.
func sshFixture(t *testing.T, s *Server) (func(), store.Host, store.Credential) {
	t.Helper()
	pass := rand.Text()
	_, raw, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, b []byte) (*ssh.Permissions, error) {
		if c.User() == "fixture" && string(b) == pass {
			return nil, nil
		}
		return nil, errors.New("expected fixture")
	}}
	_, login, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(login)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PublicKeyCallback = func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "fixture" && bytes.Equal(k.Marshal(), signer.PublicKey().Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unexpected key")
	}
	cfg.AddHostKey(key)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	handlers := sftp.InMemHandler()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go fixtureConn(conn, cfg, handlers)
		}
	}()
	ctx := t.Context()
	enc, err := s.box.Encrypt([]byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	cred, err := s.store.SaveCredential(ctx, store.Credential{Name: "SSH fixture", Kind: "password"}, enc)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(login, "")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.box.Encrypt(pem.EncodeToMemory(block))
	if err != nil {
		t.Fatal(err)
	}
	keyCred, err := s.store.SaveCredential(ctx, store.Credential{Name: "SSH key demo", Kind: "key"}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.store.SaveHost(ctx, store.Host{Username: "fixture", Name: "ssh-demo", Group: "demo", Address: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		got, err := s.store.Hosts(ctx, []string{host.ID})
		if err != nil || len(got) != 1 || got[0].HostKey != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key.PublicKey()))) {
			t.Fatal("missing learned host key", err)
		}
		other := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		if ok, err := s.store.RememberHostKey(ctx, host, other); err != nil || ok {
			t.Fatal("conflicting pin accepted", err)
		}
		if ok, err := s.store.RememberHostKey(ctx, host, got[0].HostKey); err != nil || !ok {
			t.Fatal("identical pin rejected", err)
		}
		if _, err := s.store.SaveHost(ctx, host, ""); err == nil {
			t.Fatal("stale edit cleared pin")
		}
		// A real loopback handshake must preserve the server rejection reason
		// for both types of credentials, without exposing it verbatim.
		wrong := got[0]
		wrong.Username = "invalid-fixture"
		for code, credential := range map[string]store.Credential{"password_rejected": cred, "key_rejected": keyCred} {
			c := &gin.Context{}
			detail := map[string]any{}
			c.Set("audit_detail", detail)
			client, err := s.connectSSH(c, ctx, &remoteTarget{host: wrong, cred: credential})
			if client != nil {
				client.Close()
			}
			if err == nil || detail["sshError"] != code || strings.Contains(err.Error(), pass) || strings.Contains(err.Error(), "expected fixture") {
				t.Fatalf("unexpected audit or auth response: %v %v", detail, err)
			}
			if code == "key_rejected" && !strings.Contains(err.Error(), ssh.FingerprintSHA256(signer.PublicKey())) {
				t.Fatal("expected login public key fingerprint")
			}
		}
		// 主机公钥变化（例如重装系统）时：凭据能登录就自动轮换公钥并放行，
		// 同时把轮换痕迹写进审计；这是「免人工更新公钥」的核心行为。
		// 模拟真实场景：库里仍是旧公钥（fixture 首次登记的那个），服务器已换成新公钥。
		serverKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key.PublicKey())))
		// other 是一把格式合法的公钥，用它代表「重装前那台机器的旧公钥」，
		// 与服务器当前实际公钥 serverKey 不同，正好模拟重装系统后的场景。
		oldKey := other
		if _, err := s.store.Pool.Exec(ctx, `UPDATE ansible_hosts SET host_key=$2 WHERE id=$1`, host.ID, oldKey); err != nil {
			t.Fatal(err)
		}
		before, err := s.store.Hosts(ctx, []string{host.ID})
		if err != nil || len(before) != 1 || before[0].HostKey != oldKey {
			t.Fatalf("setup stale key failed: %+v %v", before, err)
		}
		rotTarget := &remoteTarget{host: before[0], cred: cred}
		rc := &gin.Context{}
		rdetail := map[string]any{}
		rc.Set("audit_detail", rdetail)
		client, err := s.connectSSH(rc, ctx, rotTarget)
		if err != nil {
			t.Fatalf("changed key with valid credential must be auto-trusted: %v", err)
		}
		if client != nil {
			client.Close()
		}
		if rdetail["hostKeyRotated"] != true || rdetail["hostKeyFingerprint"] == "" {
			t.Fatalf("rotation must be audited: %v", rdetail)
		}
		rotated, err := s.store.Hosts(ctx, []string{host.ID})
		if err != nil || len(rotated) != 1 {
			t.Fatalf("reload after rotation: %v %v", rotated, err)
		}
		if rotated[0].HostKey != serverKey {
			t.Fatalf("host key not rotated to real server key: %q want %q", rotated[0].HostKey, serverKey)
		}
		if rotated[0].KeyRotateCount != 1 {
			t.Fatalf("rotate count = %d, want 1", rotated[0].KeyRotateCount)
		}

		// 安全底线：密钥变了而且凭据也登不上（机器可能被冒名），必须继续拦截，
		// 且拦下来时不能因为「验证失败」就把新公钥存进去。
		if _, err := s.store.Pool.Exec(ctx, `UPDATE ansible_hosts SET host_key=$2 WHERE id=$1`, host.ID, oldKey); err != nil {
			t.Fatal(err)
		}
		mismatch, err := s.store.Hosts(ctx, []string{host.ID})
		if err != nil {
			t.Fatal(err)
		}
		bad := mismatch[0]
		bad.Username = "invalid-fixture"
		badTarget := &remoteTarget{host: bad, cred: cred}
		bc := &gin.Context{}
		bc.Set("audit_detail", map[string]any{})
		client, err = s.connectSSH(bc, ctx, badTarget)
		if client != nil {
			client.Close()
		}
		if err == nil {
			t.Fatal("changed key with invalid credential must still be blocked")
		}
		after, err := s.store.Hosts(ctx, []string{host.ID})
		if err != nil {
			t.Fatal(err)
		}
		if after[0].HostKey != oldKey {
			t.Fatalf("failed verification must not rotate key: %q want %q", after[0].HostKey, oldKey)
		}
	}, host, cred
}

func fixtureConn(conn net.Conn, cfg *ssh.ServerConfig, handlers sftp.Handlers) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(90 * time.Second))
	sc, in, requests, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(requests)
	for offer := range in {
		ch, reqs, err := offer.Accept()
		if err != nil {
			return
		}
		defer ch.Close()
		for r := range reqs {
			switch r.Type {
			case "pty-req", "window-change":
				r.Reply(true, nil)
			case "shell":
				r.Reply(true, nil)
				go ssh.DiscardRequests(reqs)
				io.WriteString(ch, "OpsHub test console\r\nfixture@ssh-demo:~$ ")
				io.Copy(ch, ch)
				return
			case "subsystem":
				r.Reply(true, nil)
				fs := sftp.NewRequestServer(ch, handlers)
				defer fs.Close()
				fs.Serve()
				return
			default:
				r.Reply(false, nil)
			}
		}
	}
}

// TestPostgresHostKeyRotation 独立验证「重装系统后免人工更新公钥」：
// 用真实 SSH 握手覆盖「凭据有效→自动轮换放行」与「凭据无效→继续拦截且不改库」两条路径。
func TestPostgresHostKeyRotation(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, os.Getenv("OPSHUB_TEST_DB_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, _ := crypto.NewBox(make([]byte, 32))
	s := NewServer(&config.Config{StaticDir: t.TempDir(), JWTSecret: []byte("test"), AnsibleKnownHosts: t.TempDir() + "/missing"}, db, box, nil)
	// sshFixture 建好回环 SSH 服务与主机/凭据；先连一次完成首次公钥登记，
	// 其后 verify() 内部会验证「公钥变化时凭据有效则自动轮换、凭据无效则继续拦截」。
	verify, host, cred := sshFixture(t, s)
	if client, err := s.dialHost(ctx, &remoteTarget{host: host, cred: cred}); err != nil {
		t.Fatalf("initial connect failed: %v", err)
	} else {
		client.Close()
	}
	verify()
}

func TestSSHPermissions(t *testing.T) {
	for _, tc := range []struct {
		key               string
		term, read, write bool
	}{
		{"ansible:view", false, false, false}, {"ansible:run", false, false, false}, {"ansible:manage", false, false, false},
		{"ssh:terminal", true, false, false}, {"ssh:read", false, true, false}, {"ssh:write", false, true, true},
	} {
		p := buildPrincipal(&store.UserAccess{Role: store.Role{Permissions: []string{tc.key}}})
		if !p.Can("ansible:view") || p.Can("ssh:terminal") != tc.term || p.Can("ssh:read") != tc.read || p.Can("ssh:write") != tc.write {
			t.Errorf("bad permissions for %s", tc.key)
		}
	}
	for _, op := range []string{"terminal", "list", "upload", "download", "mkdir", "rename", "remove"} {
		meta := deriveAction("POST", "/api/v1/ssh/:id/"+op)
		if meta.action != "ssh."+op || meta.module != "ansible" {
			t.Error(op)
		}
	}
}
