package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/jump"
	"opshub/internal/store"
)

// jumpServer 启动一个只做 direct-tcpip 转发的 SSH 服务，模拟跳板机：
// 收到通道后把它接到 fixAddr，从而形成真实的单向隧道。
func jumpServer(t *testing.T, user, pass, fixAddr string) (port int, pubKey string) {
	t.Helper()
	_, raw, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, b []byte) (*ssh.Permissions, error) {
		if c.User() == user && string(b) == pass {
			return nil, nil
		}
		return nil, errors.New("bad credential")
	}}
	cfg.AddHostKey(hostKey)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for offer := range chans {
					if offer.ChannelType() != "direct-tcpip" {
						offer.Reject(ssh.UnknownChannelType, "only direct-tcpip")
						continue
					}
					ch, requests, err := offer.Accept()
					if err != nil {
						continue
					}
					go ssh.DiscardRequests(requests)
					go func() {
						defer ch.Close()
						upstream, err := net.Dial("tcp", fixAddr)
						if err != nil {
							return
						}
						defer upstream.Close()
						go io.Copy(upstream, ch)
						io.Copy(ch, upstream)
					}()
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostKey.PublicKey())))
}

func testServer(t *testing.T) *Server {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, os.Getenv("OPSHUB_TEST_DB_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	box, _ := crypto.NewBox(make([]byte, 32))
	return NewServer(&config.Config{StaticDir: t.TempDir(), JWTSecret: []byte("test"),
		AnsibleKnownHosts: t.TempDir() + "/missing"}, db, box, nil)
}

// TestPostgresJumpTunnel 验证「经跳板机访问目标」确实穿过跳板：
// 跳板机把 direct-tcpip 通道接到一个只有它知道的回环端口，
// 平台侧直连该端口不通、经跳板才通，能建连即证明走了隧道。
func TestPostgresJumpTunnel(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	s := testServer(t)

	cleanupHosts(s, "jump-fixture")
	cleanupCredentials(s, "jump fixture pw", "jump fixture bad")
	// 真正的服务端：只接受连接不做协议，用于验证隧道是否打通。
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	jumpPort, jumpPub := jumpServer(t, "hopper", "jump-pass", echo.Addr().String())

	seal := func(v string) []byte {
		enc, err := s.box.Encrypt([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		return enc
	}
	jumpCred, err := s.store.SaveCredential(ctx, store.Credential{Name: "jump fixture pw", Kind: "password"}, seal("jump-pass"))
	if err != nil {
		t.Fatal(err)
	}
	jumpHost, err := s.store.SaveHost(ctx, store.Host{Username: "hopper", Name: "jump-fixture", Group: "netops",
		Address: "127.0.0.1", Port: jumpPort, HostKey: jumpPub, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.store.Pool.Exec(ctx, `DELETE FROM ansible_hosts WHERE id=$1::uuid`, jumpHost.ID)
		s.store.Pool.Exec(ctx, `DELETE FROM credentials WHERE id=$1::uuid`, jumpCred.ID)
	})

	hops, err := jump.Resolve(ctx, s.store, &jumpHost.ID, &jumpCred.ID)
	if err != nil {
		t.Fatalf("resolve chain: %v", err)
	}
	if len(hops) != 1 {
		t.Fatalf("want 1 hop, got %d", len(hops))
	}
	conn, err := s.jump.Dial(ctx, hops, echo.Addr().String())
	if err != nil {
		t.Fatalf("dial through jump failed: %v", err)
	}
	conn.Close()

	// 凭据错误必须失败，且不能因为「连上了跳板机」就放行。
	badCred, err := s.store.SaveCredential(ctx, store.Credential{Name: "jump fixture bad", Kind: "password"}, seal("wrong-pass"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.store.Pool.Exec(ctx, `DELETE FROM credentials WHERE id=$1::uuid`, badCred.ID) })
	if _, err := s.jump.Dial(ctx, []jump.Hop{{Host: jumpHost, Cred: badCred}}, echo.Addr().String()); err == nil {
		t.Fatal("wrong jump credential must fail")
	}

	// 跳板机停用后必须给出可读错误，而不是笼统的网络不可达。
	if _, err := s.store.Pool.Exec(ctx, `UPDATE ansible_hosts SET enabled=false WHERE id=$1`, jumpHost.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jump.Resolve(ctx, s.store, &jumpHost.ID, &jumpCred.ID); err == nil || !strings.Contains(err.Error(), "已停用") {
		t.Fatalf("disabled jump host must be reported, got: %v", err)
	}
}

// cleanup 让测试可重入：上一轮失败留下的记录不能影响本轮。
func cleanupHosts(s *Server, names ...string) {
	s.store.Pool.Exec(context.Background(), `DELETE FROM ansible_hosts WHERE name=ANY($1::text[])`, names)
}

func cleanupCredentials(s *Server, names ...string) {
	s.store.Pool.Exec(context.Background(), `DELETE FROM credentials WHERE name=ANY($1::text[])`, names)
}

// TestPostgresJumpCycleRejected 验证环路与自引用都会被拦下。
func TestPostgresJumpCycleRejected(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	s := testServer(t)
	cleanupHosts(s, "cyc-a", "cyc-b")

	a, err := s.store.SaveHost(ctx, store.Host{Username: "u", Name: "cyc-a", Group: "g", Address: "127.0.0.10", Port: 22, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.store.SaveHost(ctx, store.Host{Username: "u", Name: "cyc-b", Group: "g", Address: "127.0.0.11", Port: 22, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.store.Pool.Exec(ctx, `DELETE FROM ansible_hosts WHERE id=ANY($1::uuid[])`, []string{a.ID, b.ID})
	})
	if err := s.validateJump(ctx, b.ID, &a.ID, nil); err != nil {
		t.Fatalf("first direction should be allowed: %v", err)
	}
	// 让 a 的跳板指向 b：此时链路 a → b 尚未成环。
	if _, err := s.store.Pool.Exec(ctx, `UPDATE ansible_hosts SET jump_host_id=$2 WHERE id=$1`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.validateJump(ctx, b.ID, &a.ID, nil); err == nil {
		t.Fatal("cycle b→a→b must be rejected")
	}
	// 真正落库成环（b 也指向 a），链路解析必须报错而不是无限递归。
	if _, err := s.store.Pool.Exec(ctx, `UPDATE ansible_hosts SET jump_host_id=$2 WHERE id=$1`, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.JumpChain(ctx, &b.ID); err == nil {
		t.Fatal("JumpChain must detect the cycle")
	}
	// 指向自己也要拒绝。
	if err := s.validateJump(ctx, a.ID, &a.ID, nil); err == nil {
		t.Fatal("self reference must be rejected")
	}
}

// TestPostgresJumpChainOrder 验证多跳链路的顺序是「最外层 → 最近一跳」。
func TestPostgresJumpChainOrder(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	s := testServer(t)
	cleanupHosts(s, "chain-outer", "chain-inner")
	outer, err := s.store.SaveHost(ctx, store.Host{Username: "u", Name: "chain-outer", Group: "g", Address: "127.0.0.20", Port: 22, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	inner, err := s.store.SaveHost(ctx, store.Host{Username: "u", Name: "chain-inner", Group: "g", Address: "127.0.0.21", Port: 22, Enabled: true,
		JumpHostID: &outer.ID}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.store.Pool.Exec(ctx, `DELETE FROM ansible_hosts WHERE id=ANY($1::uuid[])`, []string{outer.ID, inner.ID})
	})
	chain, err := s.store.JumpChain(ctx, &inner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 2 || chain[0].ID != outer.ID || chain[1].ID != inner.ID {
		t.Fatalf("unexpected chain order: %v -> %v", names(chain), len(chain))
	}
}

func names(hosts []store.Host) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, h.Name)
	}
	return out
}

// TestPostgresJumpKeyRotateOncePerSnapshot 覆盖「同一条链路快照被拨号两次」的场景。
//
// 真实事故：跳板机重装后公钥变化，第一次拨号已完成轮换并写库，但链路快照里还是旧公钥；
// 同一次请求紧接着再拨一次（目标机公钥复核、SFTP 重连），拿旧公钥去比对又判「已变化」，
// 而库里已是新值 → RotateHostKey 影响 0 行 → 报「保存新公钥失败」。
// 正确行为：轮换成功后必须把新公钥回写快照，第二次拨号不再重复轮换。
func TestPostgresJumpKeyRotateOncePerSnapshot(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	s := testServer(t)
	cleanupHosts(s, "rotate-jump")
	cleanupCredentials(s, "rotate pw")

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	jumpPort, jumpPub := jumpServer(t, "hopper", "jump-pass", echo.Addr().String())

	seal := func(v string) []byte {
		enc, err := s.box.Encrypt([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		return enc
	}
	cred, err := s.store.SaveCredential(ctx, store.Credential{Name: "rotate pw", Kind: "password"}, seal("jump-pass"))
	if err != nil {
		t.Fatal(err)
	}
	// 故意保存一个与真实公钥不同的值，模拟「跳板机重装后公钥变了」。
	stale := strings.TrimSpace("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIKHbY2RxH/9QJOHkg73Bh3lFDZ9ORH4C6Eos4jo9a+Y")
	host, err := s.store.SaveHost(ctx, store.Host{Username: "hopper", Name: "rotate-jump", Group: "netops",
		Address: "127.0.0.1", Port: jumpPort, HostKey: stale, Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.store.Pool.Exec(ctx, `DELETE FROM ansible_hosts WHERE id=$1::uuid`, host.ID)
		s.store.Pool.Exec(ctx, `DELETE FROM credentials WHERE id=$1::uuid`, cred.ID)
	})

	hops, err := jump.Resolve(ctx, s.store, &host.ID, &cred.ID)
	if err != nil {
		t.Fatal(err)
	}
	rotated := 0
	c := s.jump.WithRotateHook(func(store.Host, string) { rotated++ })
	for i := 0; i < 2; i++ {
		conn, err := c.Dial(ctx, hops, echo.Addr().String())
		if err != nil {
			t.Fatalf("第 %d 次拨号失败（轮换后不应再报保存失败）: %v", i+1, err)
		}
		conn.Close()
	}
	if rotated != 1 {
		t.Fatalf("同一条链路快照应只轮换一次，实际 %d 次", rotated)
	}
	// 库里应已是新公钥。
	got, err := s.store.Hosts(ctx, []string{host.ID})
	if err != nil || len(got) != 1 {
		t.Fatalf("读回主机失败: %v", err)
	}
	if strings.TrimSpace(got[0].HostKey) != strings.TrimSpace(jumpPub) {
		t.Fatalf("库中公钥应为新值，实际 %q", got[0].HostKey)
	}
	if got[0].KeyRotateCount != 1 {
		t.Fatalf("轮换计数应为 1，实际 %d", got[0].KeyRotateCount)
	}
}

