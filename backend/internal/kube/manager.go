package kube

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	metricsv "k8s.io/metrics/pkg/client/clientset/versioned"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

// Client 是某个集群的一整套客户端（typed / dynamic / metrics 共用同一 rest.Config）。
type Client struct {
	Config  *rest.Config
	Typed   *kubernetes.Clientset
	Dynamic dynamic.Interface
	Metrics *metricsv.Clientset // 可能为 nil：集群没装 metrics-server 时降级
}

type cacheEntry struct {
	fp, contextName string
	// jumpKey 记录建连时使用的跳板配置指纹：跳板机或跳板凭据变化后必须重建 client，
	// 否则会继续用旧的隧道配置访问集群。
	jumpKey string
	client  *Client
}

// Dialer 为「apiserver 不可直连」的集群返回一个连接工厂。
// 由上层（api/jump）注入，本包不感知跳板机细节，避免 kube 与 jump 相互耦合。
type Dialer func(ctx context.Context, cl *store.Cluster) (func(ctx context.Context, network, address string) (net.Conn, error), error)

// Manager 按集群 ID 缓存 client，kubeconfig 更新后指纹变化自动重建。
type Manager struct {
	store *store.Store
	box   *crypto.Box
	// Tunnel 非空时，带跳板配置的集群会通过它建立到 apiserver 的连接。
	Tunnel Dialer

	mu    sync.RWMutex
	cache map[string]*cacheEntry
}

func NewManager(st *store.Store, box *crypto.Box) *Manager {
	return &Manager{store: st, box: box, cache: map[string]*cacheEntry{}}
}

// jumpKey 把集群的跳板配置折叠成一个缓存键，配置一变就重建 client。
func jumpKey(cl *store.Cluster) string {
	if cl.JumpHostID == nil || *cl.JumpHostID == "" {
		return ""
	}
	key := *cl.JumpHostID
	if cl.JumpCredentialID != nil {
		key += "|" + *cl.JumpCredentialID
	}
	return key
}

// ClusterInfo 是 kubeconfig 校验结果。
type ClusterInfo struct {
	Context        string `json:"context"`
	Server         string `json:"server"`
	Version        string `json:"version"`
	NodeCount      int    `json:"nodeCount"`
	NamespaceCount int    `json:"namespaceCount"`
}

// BuildConfig 解析 kubeconfig。contextName 为空时用 current-context；
// current-context 指向的 context 不存在但 kubeconfig 里恰好只有一个 context 时自动兜底。
func BuildConfig(raw []byte, contextName string) (*rest.Config, string, error) {
	apiCfg, err := clientcmd.Load(raw)
	if err != nil {
		return nil, "", fmt.Errorf("解析 kubeconfig 失败: %w", err)
	}
	if len(apiCfg.Contexts) == 0 && len(apiCfg.Clusters) == 0 {
		return nil, "", errors.New("kubeconfig 内容不完整：缺少 clusters 与 contexts，请确认粘贴的是完整 kubeconfig（而不是仅 clusters/users 片段）")
	}
	contextName = strings.TrimSpace(contextName)
	explicit := contextName != ""
	names := make([]string, 0, len(apiCfg.Contexts))
	for k := range apiCfg.Contexts {
		names = append(names, k)
	}
	sort.Strings(names)
	avail := "（kubeconfig 里没有任何 context）"
	if len(names) > 0 {
		avail = strings.Join(names, ", ")
	}
	current := strings.TrimSpace(apiCfg.CurrentContext)
	if !explicit {
		contextName = current
		if contextName == "" {
			if len(names) == 1 {
				contextName = names[0]
			} else if len(names) > 1 {
				return nil, "", fmt.Errorf("kubeconfig 缺少 current-context，请在「Context（可选）」里指定一个：%s", avail)
			}
		}
	}
	if contextName == "" {
		return nil, "", fmt.Errorf("kubeconfig 中没有可用的 context（可用 context：%s）", avail)
	}
	if _, ok := apiCfg.Contexts[contextName]; !ok {
		if !explicit && len(names) == 1 {
			// current-context 是悬空的，但只有唯一 context，直接用它
			contextName = names[0]
		} else if !explicit {
			return nil, "", fmt.Errorf("kubeconfig 的 current-context %q 在 contexts 里不存在；可用 context：%s（请清空「Context（可选）」或改填其中之一）", contextName, avail)
		} else {
			return nil, "", fmt.Errorf("指定的 context %q 在 kubeconfig 里不存在；可用 context：%s（该字段留空则自动用 current-context）", contextName, avail)
		}
	}
	cc := clientcmd.NewNonInteractiveClientConfig(*apiCfg, contextName, &clientcmd.ConfigOverrides{}, nil)
	rc, err := cc.ClientConfig()
	if err != nil {
		return nil, "", fmt.Errorf("生成 rest.Config 失败: %w", err)
	}
	rc.QPS = 50
	rc.Burst = 100
	rc.UserAgent = "opshub/1.0"
	return rc, contextName, nil
}

func newClient(rc *rest.Config) (*Client, error) {
	typed, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	c := &Client{Config: rc, Typed: typed, Dynamic: dyn}
	if mc, err := metricsv.NewForConfig(rc); err == nil {
		c.Metrics = mc
	}
	return c, nil
}

// Validate 真正调用集群，确认连通性与基本权限。
// dial 非空时 apiserver 的所有连接都经该工厂建立（用于跳板机场景）。
func Validate(ctx context.Context, raw []byte, contextName string, dial func(ctx context.Context, network, address string) (net.Conn, error)) (*ClusterInfo, string, error) {
	rc, ctxName, err := BuildConfig(raw, contextName)
	if err != nil {
		return nil, "", err
	}
	if dial != nil {
		rc.Dial = dial
	}
	c, err := newClient(rc)
	if err != nil {
		return nil, "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	info := &ClusterInfo{Context: ctxName, Server: rc.Host}
	ver, err := c.serverVersion(cctx)
	if err != nil {
		return nil, "", fmt.Errorf("连接集群失败: %w", err)
	}
	info.Version = ver
	info.NamespaceCount, err = countResources(cctx, c.Typed.CoreV1().Namespaces().List)
	if err != nil {
		return nil, "", fmt.Errorf("列举命名空间失败: %w", err)
	}
	info.NodeCount, _ = countResources(cctx, c.Typed.CoreV1().Nodes().List)
	return info, ctxName, nil
}

// Get 返回指定集群的客户端（带缓存）。
func (m *Manager) Get(ctx context.Context, clusterID string) (*Client, error) {
	cl, err := m.store.GetCluster(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	return m.clientFor(cl)
}

// 探活已持有集群快照，直接复用，避免每个集群再查询一次数据库。
func (m *Manager) clientFor(cl *store.Cluster) (*Client, error) {
	clusterID := cl.ID
	jk := jumpKey(cl)
	m.mu.RLock()
	if e, ok := m.cache[clusterID]; ok && e.fp == cl.KubeconfigFP && e.contextName == cl.CurrentContext && e.jumpKey == jk {
		m.mu.RUnlock()
		return e.client, nil
	}
	m.mu.RUnlock()

	raw, err := m.box.Decrypt(cl.KubeconfigEnc)
	if err != nil {
		return nil, fmt.Errorf("解密 kubeconfig 失败: %w", err)
	}
	rc, _, err := BuildConfig(raw, cl.CurrentContext)
	if err != nil {
		return nil, err
	}
	// apiserver 不可直连时，把所有 TCP 拨号改走跳板隧道（含 exec/attach 的 SPDY 连接）。
	if jk != "" && m.Tunnel != nil {
		dial, err := m.Tunnel(context.Background(), cl)
		if err != nil {
			return nil, fmt.Errorf("建立跳板通道失败: %w", err)
		}
		rc.Dial = dial
	}
	c, err := newClient(rc)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.cache[clusterID] = &cacheEntry{fp: cl.KubeconfigFP, contextName: cl.CurrentContext, jumpKey: jk, client: c}
	m.mu.Unlock()
	return c, nil
}

func (m *Manager) Invalidate(clusterID string) {
	m.mu.Lock()
	delete(m.cache, clusterID)
	m.mu.Unlock()
}

// Refresh 探活并刷新集群状态、版本、节点数。
func (m *Manager) Refresh(ctx context.Context, cl *store.Cluster) error {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	next := *cl
	next.Status = "offline"
	if c, err := m.clientFor(cl); err == nil {
		if v, err := c.serverVersion(probe); err == nil {
			now := time.Now()
			next.Status, next.Version, next.LastSeenAt = "online", v, &now
			if n, err := countResources(probe, c.Typed.CoreV1().Nodes().List); err == nil {
				next.NodeCount = n
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.store.UpdateClusterStatus(ctx, &next)
}

// StartProber 后台每 60s 刷新所有集群状态；启动时立即跑一轮。
func (m *Manager) StartProber(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	go func() {
		run := func() {
			// 多副本部署时每轮只由一个副本执行全量探活（advisory lock 选主，异常退出自动释放）。
			release, ok, err := m.store.TryAdvisoryLock(ctx, store.LockClusterProber)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("获取集群探活选主锁失败: %v", err)
				}
				return
			}
			if !ok {
				return
			}
			defer release()
			list, err := m.store.ListClusters(ctx)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("获取探活集群列表失败: %v", err)
				}
				return
			}
			var probes errgroup.Group
			probes.SetLimit(8)
			for _, cl := range list {
				if ctx.Err() != nil {
					break
				}
				probes.Go(func() error { return m.Refresh(ctx, cl) })
			}
			if err := probes.Wait(); err != nil && ctx.Err() == nil {
				log.Printf("更新集群探活状态失败: %v", err)
			}
		}
		run()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()
}

// helper: 判断是否是 K8s 的 forbidden/notfound 错误（给 API 层返回合适状态码用）
func IsNotFound(err error) bool { return err != nil && kubernetesIsNotFound(err) }

func kubernetesIsNotFound(err error) bool {
	type status interface{ Status() metav1.Status }
	var s status
	if errors.As(err, &s) {
		return s.Status().Code == 404 || s.Status().Reason == metav1.StatusReasonNotFound
	}
	return false
}
