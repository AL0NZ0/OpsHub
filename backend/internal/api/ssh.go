package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"opshub/internal/jump"
	"opshub/internal/store"
)

type remoteTarget struct {
	host store.Host
	cred store.Credential
	// 本次连接中主机公钥是否被自动轮换，供审计记录使用。
	rotatedFingerprint string
	// 经跳板机连接时预先解析好的链路；为空表示直连。
	jumpHops []jump.Hop
	// 链路上被自动轮换公钥的跳板机，供审计记录使用。
	jumpRotated []string
}

func (s *Server) registerSSH(g *gin.RouterGroup) {
	a := g.Group("/ssh/:id")
	a.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if c.Request.Method != "GET" && (!strings.HasPrefix(c.GetHeader("Authorization"), "Bearer ") || strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")) == "") {
			Fail(c, 403, "请通过平台登录后操作")
			return
		}
		c.Next()
	})
	a.GET("/terminal", s.perm("ssh:terminal"), s.terminal)
	for _, op := range []string{"list", "download", "upload", "mkdir", "rename", "remove"} {
		perm := "ssh:write"
		if op == "list" || op == "download" {
			perm = "ssh:read"
		}
		a.POST("/"+op, s.perm(perm), func(c *gin.Context) { s.files(c, op) })
	}
}

// 浏览器只提交已选资源的 ID 和版本，不能传连接地址、用户名或密码。
func (s *Server) target(c *gin.Context) *remoteTarget {
	t := &remoteTarget{}
	hv, _ := strconv.Atoi(c.Query("hostVersion"))
	cv, _ := strconv.Atoi(c.Query("credentialVersion"))
	if hv < 1 || cv < 1 || c.Query("credential") == "" {
		Fail(c, 400, "请选择主机与凭据")
		return nil
	}
	ctx := c.Request.Context()
	hosts, err := s.store.Hosts(ctx, []string{c.Param("id")})
	if err != nil || len(hosts) != 1 || !hosts[0].Enabled || hosts[0].Version != hv {
		Fail(c, 409, "主机已变更、停用或不存在，请刷新")
		return nil
	}
	t.host = hosts[0]
	if t.host.Username == "" {
		Fail(c, 400, "请先在主机设置中填写 SSH 登录用户")
		return nil
	}
	t.cred, err = s.store.Credential(ctx, c.Query("credential"))
	if err != nil || t.cred.Version != cv {
		Fail(c, 409, "凭据已变更，请刷新后重选")
		return nil
	}
	// 跳板链在进入连接前解析完，失败就直接给出可操作的提示，避免到握手时才暴露。
	hops, err := jump.Resolve(ctx, s.store, t.host.JumpHostID, t.host.JumpCredentialID)
	if err != nil {
		Fail(c, 409, "跳板机配置不可用："+err.Error())
		return nil
	}
	t.jumpHops = hops
	c.Set("audit_target_name", t.host.Name)
	detail := map[string]any{"credentialId": t.cred.ID, "username": t.host.Username}
	if len(hops) > 0 {
		names := make([]string, 0, len(hops))
		for _, h := range hops {
			names = append(names, h.Host.Name)
		}
		detail["jumpHosts"] = names
	}
	c.Set("audit_detail", detail)
	return t
}

func (s *Server) dialHost(ctx context.Context, t *remoteTarget) (*ssh.Client, error) {
	trustErr := &sshFailure{"host_key_mismatch", "主机公钥与已保存记录不符，连接已拦截。请先核实服务器身份，再更新公钥"}
	// 主机密钥已变化（例如重装系统）时，记录首次握手看到的新公钥。
	// 两阶段握手：先不发送任何凭据拿到新公钥，再用凭据登录；只有登录成功才认为
	// 「能登录这台机器的人确认它就是同一台机器」，随后自动轮换公钥。
	var changedKey ssh.PublicKey
	var verify ssh.HostKeyCallback
	if t.host.HostKey != "" {
		expected, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.host.HostKey))
		if err != nil {
			// 已保存的公钥本身损坏（例如手工改坏、导入时截断）：不能因此把机器永久锁死，
			// 记下首次见到的公钥并走「凭据验证后自动更新」同一套流程修复。
			log.Printf("主机 %s(%s) 已保存的公钥无法解析，将按公钥变更流程重新确认", t.host.Name, t.host.Address)
			verify = func(_ string, _ net.Addr, key ssh.PublicKey) error {
				changedKey = key
				return trustErr
			}
		} else {
			verify = func(_ string, _ net.Addr, key ssh.PublicKey) error {
				if !bytes.Equal(expected.Marshal(), key.Marshal()) {
					changedKey = key
					return trustErr
				}
				return nil
			}
		}
	} else if path := s.Automation.Runner.KnownHosts; path != "" {
		v, err := knownhosts.New(path)
		if err == nil {
			verify = v
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, &sshFailure{"known_hosts", "无法读取或解析 known_hosts，请联系管理员"}
		}
	}
	check := func(host string, addr net.Addr, key ssh.PublicKey) error {
		if verify != nil {
			err := verify(host, addr, key)
			if err == nil {
				return nil
			}
			var unknown *knownhosts.KeyError
			if !errors.As(err, &unknown) || len(unknown.Want) != 0 {
				return trustErr
			}
		}
		if _, cert := key.(*ssh.Certificate); cert {
			return trustErr
		}
		// 首次见到普通主机密钥：先原子登记，再允许 SSH 发送登录凭据。
		pin := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		ok, err := s.store.RememberHostKey(ctx, t.host, pin)
		if err != nil {
			return &sshFailure{"host_key_store", "保存主机公钥失败，请稍后重试"}
		}
		if !ok {
			return trustErr
		}
		return nil
	}
	enc, err := s.store.CredentialCiphertext(ctx, t.cred)
	if err != nil {
		return nil, &sshFailure{"credential_stale", "凭据已失效，请重新选择"}
	}
	secret, err := s.box.Decrypt(enc)
	if err != nil {
		return nil, &sshFailure{"credential_decrypt", "无法解密凭据"}
	}
	defer clear(secret)
	var auth ssh.AuthMethod
	observation := authObservation{method: "password"}
	var fingerprint string
	if t.cred.Kind == "key" {
		key, err := ssh.ParsePrivateKey(secret)
		if err != nil {
			return nil, &sshFailure{"key_invalid", "私钥不可用"}
		}
		auth = ssh.PublicKeys(key)
		observation.method = "publickey"
		fingerprint = ssh.FingerprintSHA256(key.PublicKey())
	} else {
		auth = ssh.Password(string(secret))
	}
	addr := net.JoinHostPort(t.host.Address, strconv.Itoa(t.host.Port))
	// dial 负责拿到一条到目标机的 TCP 通道：直连为裸 TCP，有跳板则是逐跳 SSH 隧道。
	dial := func(ctx context.Context) (net.Conn, error) { return s.dialTarget(ctx, t, addr) }
	client, err := s.handshake(ctx, dial, addr, t, auth, observation, check, &fingerprint)
	if err == nil {
		return client, nil
	}
	var failure *sshFailure
	if !errors.As(err, &failure) || failure.code != "host_key_mismatch" || changedKey == nil {
		return nil, err
	}
	// 走到这里说明主机密钥确实变了。用本次见到的新公钥再登录一次：
	// 认证成功 = 凭据持有者认可这台机器，平台自动轮换公钥并继续本次连接；
	// 认证失败 = 可能是冒名或凭据已失效，维持拦截。
	pin := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(changedKey)))
	probe := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if bytes.Equal(key.Marshal(), changedKey.Marshal()) {
			return nil
		}
		return trustErr
	}
	client, probeErr := s.handshake(ctx, dial, addr, t, auth, observation, probe, &fingerprint)
	if probeErr != nil {
		// 认证失败时要让用户看到「真正的原因」（密码错/公钥被拒），
		// 但仍保留主机公钥已变化的提示，否则容易被误判为只是密码问题。
		if f, ok := probeErr.(*sshFailure); ok && f.code != "host_key_mismatch" {
			return nil, &sshFailure{f.code, "主机公钥已变化，自动确认失败：" + f.message + "。请确认机器身份后重试"}
		}
		return nil, trustErr
	}
	rotated, rotateErr := s.store.RotateHostKey(ctx, t.host.ID, t.host.HostKey, pin)
	if rotateErr != nil {
		client.Close()
		return nil, &sshFailure{"host_key_store", "主机公钥已变化且登录成功，但保存新公钥失败，请稍后重试"}
	}
	if !rotated {
		client.Close()
		return nil, trustErr
	}
	log.Printf("主机 %s(%s) 的公钥已变化，凭据验证通过后自动更新（新指纹 %s）",
		t.host.Name, t.host.Address, ssh.FingerprintSHA256(changedKey))
	t.rotatedFingerprint = ssh.FingerprintSHA256(changedKey)
	return client, nil
}

// dialTarget 建立到目标机的 TCP 通道。有跳板机时逐跳建隧道，
// 目标机自身的公钥校验仍由 handshake 里的既有逻辑负责。
func (s *Server) dialTarget(ctx context.Context, t *remoteTarget, addr string) (net.Conn, error) {
	if len(t.jumpHops) == 0 {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	// 跳板机的公钥也可能因重装变化，轮换痕迹同样要留在本次审计里。
	c := s.jump.WithRotateHook(func(h store.Host, fingerprint string) {
		t.jumpRotated = append(t.jumpRotated, h.Name+" "+fingerprint)
	})
	conn, err := c.Dial(ctx, t.jumpHops, addr)
	if err != nil {
		return nil, &sshFailure{"jump_failed", "经跳板机连接失败: " + err.Error()}
	}
	return conn, nil
}

// handshake 完成一次完整 SSH 握手（含认证），用于首次连接与「公钥变更后复核」两处。
// dial 只在需要时被调用，保证「公钥不匹配」的探测不会重复消耗跳板链路。
func (s *Server) handshake(ctx context.Context, dial func(context.Context) (net.Conn, error), addr string, t *remoteTarget,
	auth ssh.AuthMethod, observation authObservation, hostKey ssh.HostKeyCallback, fingerprint *string) (*ssh.Client, error) {
	conn, err := dial(ctx)
	if err != nil {
		if failure, ok := err.(*sshFailure); ok {
			return nil, failure
		}
		return nil, observation.failure(err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	obs := observation
	cc, ch, rq, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: t.host.Username, Auth: []ssh.AuthMethod{auth},
		HostKeyCallback: hostKey, AuthCallback: obs.observe,
	})
	if err != nil {
		conn.Close()
		var verification *sshFailure
		if errors.As(err, &verification) {
			return nil, verification
		}
		issue := obs.failure(err)
		if issue.code == "key_rejected" && fingerprint != nil && *fingerprint != "" {
			issue.message += "。本次登录公钥指纹 " + *fingerprint
		}
		return nil, issue
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(cc, ch, rq), nil
}

func (s *Server) terminal(c *gin.Context) {
	t := s.target(c)
	if t == nil {
		return
	}
	origin, err := url.Parse(c.GetHeader("Origin"))
	if err != nil || origin.Host == "" || (origin.Scheme != "https" && origin.Scheme != "http") ||
		!strings.EqualFold(origin.Host, c.Request.Host) {
		Fail(c, 403, "终端需要同源访问")
		return
	}
	up := websocket.Upgrader{}
	ws, err := up.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(128 << 10)
	out := &socketOutput{conn: ws}
	fail := func(msg string) { c.Set("audit_result", "failed"); out.control("error", msg) }
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Hour)
	defer cancel()
	client, err := s.connectSSH(c, ctx, t)
	if err != nil {
		fail(err.Error())
		return
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close(); client.Close() })
	defer stop()
	setup := time.AfterFunc(15*time.Second, func() { client.Close() })
	defer setup.Stop()
	session, err := client.NewSession()
	if err != nil {
		fail("无法建立 SSH 会话")
		return
	}
	defer session.Close()
	session.Stdout = out
	session.Stderr = out
	stdin, err := session.StdinPipe()
	if err != nil || session.RequestPty("xterm-256color", 30, 100, ssh.TerminalModes{ssh.ECHO: 1}) != nil || session.Shell() != nil {
		fail("主机未允许交互式终端")
		return
	}
	setup.Stop()
	out.control("ready", "")
	go func() { session.Wait(); out.control("exit", "远端已结束会话"); cancel() }()
	uid := c.GetString("uid")
	exp, _ := c.Get("expires")
	deadline, _ := exp.(time.Time)
	go func() {
		tick := time.NewTicker(25 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					cancel()
					return
				}
				if !s.stillAllowed(ctx, t, uid, deadline) {
					out.control("exit", "权限、主机或凭据已变化，请重新连接")
					cancel()
					return
				}
			}
		}
	}()
	ws.SetReadDeadline(time.Now().Add(75 * time.Second))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(75 * time.Second)) })
	idle := time.AfterFunc(20*time.Minute, cancel)
	defer idle.Stop()
	for {
		kind, b, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			idle.Reset(20 * time.Minute)
			if _, err := stdin.Write(b); err != nil {
				return
			}
		} else {
			var size struct{ Rows, Cols int }
			if json.Unmarshal(b, &size) == nil && size.Rows > 0 && size.Rows <= 500 && size.Cols > 0 && size.Cols <= 1000 {
				if session.WindowChange(size.Rows, size.Cols) != nil {
					return
				}
			}
		}
	}
}

func (s *Server) stillAllowed(ctx context.Context, t *remoteTarget, uid string, exp time.Time) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !exp.IsZero() && time.Now().After(exp) {
		return false
	}
	ua, err := s.store.GetUserAccess(ctx, uid)
	if err != nil || ua.Disabled || !buildPrincipal(ua).Can("ssh:terminal") {
		return false
	}
	h, err := s.store.Hosts(ctx, []string{t.host.ID})
	if err != nil || len(h) != 1 || !h[0].Enabled || h[0].Version != t.host.Version {
		return false
	}
	cr, err := s.store.Credential(ctx, t.cred.ID)
	return err == nil && cr.Version == t.cred.Version
}

type socketOutput struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (o *socketOutput) send(kind int, b []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return o.conn.WriteMessage(kind, b)
}
func (o *socketOutput) Write(p []byte) (int, error) {
	if o.send(websocket.BinaryMessage, p) != nil {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}
func (o *socketOutput) control(kind, msg string) {
	b, _ := json.Marshal(map[string]string{"type": kind, "message": msg})
	o.send(websocket.TextMessage, b)
}
