// Package jump 提供「经跳板机访问目标」的统一通道。
//
// 设计取向：
//   - 跳板机不新增一套资源，直接复用主机清单（地址、登录用户、公钥固定、凭据、审计都是现成的）；
//   - 平台侧的 SSH 终端、SFTP、k8s apiserver 隧道共用本包，避免三份实现；
//   - 每一跳都独立做主机公钥校验与自动轮换，安全模型与直连目标完全一致；
//   - 不信任「能连上跳板机」就等于可信，链路只是传输层，目标机仍走原有校验。
package jump

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

// errKeyChanged 表示本次握手看到的主机公钥与已保存的不一致。
// 用独立错误区分「公钥变了」与「连不上/认证失败」，上层据此决定是否走复核轮换。
var errKeyChanged = errors.New("主机公钥与已保存记录不符")

// Hop 是一条跳板链路中的一跳。
type Hop struct {
	Host store.Host
	Cred store.Credential
}

// Connector 负责建立跳板链路。所有方法都不持有长连接状态，可并发使用。
type Connector struct {
	store *store.Store
	box   *crypto.Box
	// KnownHosts 仅用于「尚未固定公钥」的兜底校验，与直连目标时一致。
	KnownHosts string
	Timeout    time.Duration
	// OnRotate 在某一跳的公钥被自动轮换后回调，用于写审计。
	OnRotate func(host store.Host, fingerprint string)
}

func NewConnector(st *store.Store, box *crypto.Box, knownHosts string) *Connector {
	return &Connector{store: st, box: box, KnownHosts: knownHosts, Timeout: 15 * time.Second}
}

func (c *Connector) timeout() time.Duration {
	if c.Timeout <= 0 {
		return 15 * time.Second
	}
	return c.Timeout
}

// WithRotateHook 返回一个带轮换回调的副本。副本与原对象共享底层连接能力，
// 但回调互不影响，便于按请求/按任务独立收集审计信息。
func (c *Connector) WithRotateHook(hook func(host store.Host, fingerprint string)) *Connector {
	cp := *c
	cp.OnRotate = hook
	return &cp
}

// Dial 建立到 targetAddr（host:port）的连接。hops 为空表示直连。
// 返回的 net.Conn 是纯 TCP 隧道，调用方在上面继续跑自己的协议（SSH 握手、TLS 等）。
func (c *Connector) Dial(ctx context.Context, hops []Hop, targetAddr string) (net.Conn, error) {
	if len(hops) == 0 {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", targetAddr)
	}
	// 链式建连：每一跳都通过上一跳的隧道拨号。clients 需全部保活到目标连接结束。
	clients := make([]*ssh.Client, 0, len(hops))
	cleanup := func() {
		for i := len(clients) - 1; i >= 0; i-- {
			clients[i].Close()
		}
	}
	var conn net.Conn
	var err error
	// 用下标取址而不是拷贝：某一跳的公钥被轮换后要把新值写回这条链路快照，
	// 否则同一次请求里第二次拨号（公钥变更复核、SFTP 重连）还会拿旧公钥去比对，
	// 把已完成轮换的跳板机误判成「保存新公钥失败」。切片共享底层数组，调用方也能看到更新。
	for i := range hops {
		hop := &hops[i]
		var client *ssh.Client
		if i == 0 {
			client, err = c.connectHop(ctx, hop)
		} else {
			client, err = c.connectHopOver(ctx, hop, clients[i-1])
		}
		if err != nil {
			cleanup()
			return nil, err
		}
		clients = append(clients, client)
		if i == len(hops)-1 {
			conn, err = client.Dial("tcp", targetAddr)
			if err != nil {
				cleanup()
				return nil, fmt.Errorf("经跳板机 %s 连接 %s 失败: %w", hop.Host.Name, targetAddr, err)
			}
		}
	}
	if conn == nil {
		cleanup()
		return nil, errors.New("跳板链路建立失败")
	}
	return &tunnelConn{Conn: conn, clients: clients}, nil
}

// tunnelConn 在连接关闭时一并关闭链路上的所有 SSH 客户端，避免泄漏。
type tunnelConn struct {
	net.Conn
	clients []*ssh.Client
}

func (t *tunnelConn) Close() error {
	err := t.Conn.Close()
	for i := len(t.clients) - 1; i >= 0; i-- {
		t.clients[i].Close()
	}
	return err
}

// connectHop 直连一跳跳板机。
func (c *Connector) connectHop(ctx context.Context, hop *Hop) (*ssh.Client, error) {
	addr := net.JoinHostPort(hop.Host.Address, strconv.Itoa(hop.Host.Port))
	direct := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	conn, err := direct(ctx)
	if err != nil {
		return nil, fmt.Errorf("连接跳板机 %s（%s）失败: %w", hop.Host.Name, addr, err)
	}
	return c.handshakeHop(ctx, hop, conn, direct)
}

// connectHopOver 通过上一跳的隧道连接下一跳。
func (c *Connector) connectHopOver(ctx context.Context, hop *Hop, via *ssh.Client) (*ssh.Client, error) {
	addr := net.JoinHostPort(hop.Host.Address, strconv.Itoa(hop.Host.Port))
	// 公钥复核时必须沿同一条路径重连，否则多级跳板里的内层跳会连不上。
	over := func(context.Context) (net.Conn, error) { return via.Dial("tcp", addr) }
	conn, err := over(ctx)
	if err != nil {
		return nil, fmt.Errorf("经上一跳连接跳板机 %s（%s）失败: %w", hop.Host.Name, addr, err)
	}
	return c.handshakeHop(ctx, hop, conn, over)
}

// handshakeHop 对一跳跳板机完成「校验公钥 → 认证」。公钥变化时用凭据复核后自动轮换，
// 与直连目标机的策略保持一致，避免重装跳板机后需要人工介入。
// redial 在需要复核公钥时重开一条到本跳的连接（沿原路径）。
func (c *Connector) handshakeHop(ctx context.Context, hop *Hop, conn net.Conn, redial func(context.Context) (net.Conn, error)) (*ssh.Client, error) {
	auth, method, fp, err := c.authFor(ctx, hop.Cred)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("跳板机 %s：%w", hop.Host.Name, err)
	}
	addr := net.JoinHostPort(hop.Host.Address, strconv.Itoa(hop.Host.Port))
	var changed ssh.PublicKey
	verify, err := c.verifyFor(ctx, hop.Host, &changed)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("跳板机 %s：%w", hop.Host.Name, err)
	}
	client, herr := c.handshake(ctx, conn, addr, hop.Host.Username, auth, method, fp, verify)
	if herr == nil {
		// 未固定公钥时 verifyFor 可能已顺手登记了公钥，回写快照，后续同请求的拨号不必再登记。
		c.syncPin(hop)
		return client, nil
	}
	if !errors.Is(herr, errKeyChanged) || changed == nil {
		return nil, fmt.Errorf("跳板机 %s：%w", hop.Host.Name, herr)
	}
	// 公钥变了：用已配置凭据对新公钥再认证一次，成功才认这台机器。
	pin := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(changed)))
	probe := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if bytes.Equal(key.Marshal(), changed.Marshal()) {
			return nil
		}
		return errKeyChanged
	}
	conn2, derr := redial(ctx)
	if derr != nil {
		return nil, fmt.Errorf("跳板机 %s 公钥已变化，复核连接失败: %w", hop.Host.Name, derr)
	}
	client, herr = c.handshake(ctx, conn2, addr, hop.Host.Username, auth, method, fp, probe)
	if herr != nil {
		return nil, fmt.Errorf("跳板机 %s 公钥已变化，凭据复核未通过：%w。请确认机器身份后重试", hop.Host.Name, herr)
	}
	ok, rerr := c.store.RotateHostKey(ctx, hop.Host.ID, hop.Host.HostKey, pin)
	if rerr != nil || !ok {
		client.Close()
		return nil, fmt.Errorf("跳板机 %s 公钥已变化且登录成功，但保存新公钥失败，请稍后重试", hop.Host.Name)
	}
	// 把新公钥写回链路快照：同一次请求里可能还要再拨一次（目标机复核、SFTP 重连），
	// 若仍拿旧快照比对，会重复判定「公钥已变化」，而库里已是新值，轮换必然落空。
	hop.Host.HostKey = pin
	rotated := ssh.FingerprintSHA256(changed)
	log.Printf("跳板机 %s(%s) 的公钥已变化，凭据验证通过后自动更新（新指纹 %s）", hop.Host.Name, hop.Host.Address, rotated)
	if c.OnRotate != nil {
		c.OnRotate(hop.Host, rotated)
	}
	return client, nil
}

// syncPin 在首次登记公钥后读回库中的最新值，保持链路快照与数据库一致。
func (c *Connector) syncPin(hop *Hop) {
	if hop.Host.HostKey != "" {
		return
	}
	hosts, err := c.store.Hosts(context.Background(), []string{hop.Host.ID})
	if err == nil && len(hosts) == 1 {
		hop.Host.HostKey = hosts[0].HostKey
	}
}

// verifyFor 构造主机公钥校验回调。changed 会在「公钥不匹配」时被写入本次看到的公钥。
func (c *Connector) verifyFor(ctx context.Context, host store.Host, changed *ssh.PublicKey) (ssh.HostKeyCallback, error) {
	if host.HostKey == "" {
		// 未固定公钥：首次连接即登记，与直连目标的「首次自动」行为一致。
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if _, ok := key.(*ssh.Certificate); ok {
				return errKeyChanged
			}
			pin := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
			ok, err := c.store.RememberHostKey(ctx, host, pin)
			if err != nil {
				return fmt.Errorf("保存跳板机公钥失败: %w", err)
			}
			if !ok {
				return errKeyChanged
			}
			return nil
		}, nil
	}
	expected, _, _, _, err := ssh.ParseAuthorizedKey([]byte(host.HostKey))
	if err != nil {
		// 已保存公钥损坏（手工改坏/导入截断）不能把机器锁死，走复核流程修复。
		log.Printf("跳板机 %s(%s) 已保存的公钥无法解析，将按公钥变更流程重新确认", host.Name, host.Address)
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			*changed = key
			return errKeyChanged
		}, nil
	}
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if !bytes.Equal(expected.Marshal(), key.Marshal()) {
			*changed = key
			return errKeyChanged
		}
		return nil
	}, nil
}

// authFor 解密并解析凭据。返回认证方式与用于诊断展示的指纹。
func (c *Connector) authFor(ctx context.Context, cred store.Credential) (ssh.AuthMethod, string, string, error) {
	enc, err := c.store.CredentialCiphertext(ctx, cred)
	if err != nil {
		return nil, "", "", errors.New("凭据已失效，请重新选择")
	}
	secret, err := c.box.Decrypt(enc)
	if err != nil {
		return nil, "", "", errors.New("无法解密凭据")
	}
	defer clear(secret)
	if cred.Kind == "key" {
		key, err := ssh.ParsePrivateKey(secret)
		if err != nil {
			return nil, "", "", errors.New("私钥不可用")
		}
		return ssh.PublicKeys(key), "publickey", ssh.FingerprintSHA256(key.PublicKey()), nil
	}
	return ssh.Password(string(secret)), "password", "", nil
}

// handshake 在已打开的连接上完成 SSH 握手。
func (c *Connector) handshake(ctx context.Context, conn net.Conn, addr, user string,
	auth ssh.AuthMethod, method, fingerprint string, hostKey ssh.HostKeyCallback) (*ssh.Client, error) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(c.timeout()))
	cc, ch, rq, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: hostKey,
	})
	if err != nil {
		conn.Close()
		if errors.Is(err, errKeyChanged) {
			return nil, errKeyChanged
		}
		// 认证失败：保留可读原因，但不回显凭据内容。
		reason := strings.TrimPrefix(err.Error(), "ssh: handshake failed: ")
		if strings.HasPrefix(reason, "ssh: unable to authenticate") {
			if method == "publickey" {
				return nil, fmt.Errorf("登录公钥被拒绝（本次指纹 %s），请核对跳板机的登录用户与 authorized_keys", fingerprint)
			}
			return nil, errors.New("登录密码被拒绝，请核对跳板机的登录用户与密码")
		}
		return nil, fmt.Errorf("SSH 握手失败: %s", reason)
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(cc, ch, rq), nil
}

// Resolve 把「目标机上的跳板配置」解析成完整链路，并确保每一跳都有可用凭据。
//
// jumpHostID/jumpCredID 是目标（主机或集群）自己指向上一跳的配置；链路上的每一跳
// 再从它自己的 jump_host_id 继续往上，直到没有更多跳为止。
func Resolve(ctx context.Context, st *store.Store, jumpHostID, jumpCredID *string) ([]Hop, error) {
	chain, err := st.JumpChain(ctx, jumpHostID)
	if err != nil {
		return nil, err
	}
	hops := make([]Hop, 0, len(chain))
	for i, h := range chain {
		if !h.Enabled {
			return nil, fmt.Errorf("跳板机 %s 已停用，请先在主机清单中启用", h.Name)
		}
		if h.Username == "" {
			return nil, fmt.Errorf("跳板机 %s 未设置 SSH 登录用户", h.Name)
		}
		// 最近一跳用目标自己的跳板凭据，更外层的跳用各自主机的跳板凭据。
		credID := h.JumpCredentialID
		if i == 0 {
			credID = jumpCredID
		}
		if credID == nil || *credID == "" {
			return nil, fmt.Errorf("跳板机 %s 未选择登录凭据，请先在主机清单中为它设置跳板凭据", h.Name)
		}
		cred, err := st.Credential(ctx, *credID)
		if err != nil {
			return nil, fmt.Errorf("跳板机 %s 的凭据不存在，请重新选择", h.Name)
		}
		hops = append(hops, Hop{Host: h, Cred: cred})
	}
	return hops, nil
}