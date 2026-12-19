// Package topology 负责每集群服务拓扑的快照拼装：
//   - K8s 侧每次实时发现选中的命名空间里的 Ingress / Service / 工作负载及其关系，
//     并把 Pod / Deployment 的异常原因（CrashLoopBackOff、镜像拉取失败、调度失败、OOMKilled…）带进节点；
//   - 业务侧节点与连线来自管理员手工维护的文档，按绑定的 Prometheus 查询实时判定状态；
//   - 手工节点的状态翻转带滞回（连续 3 次评估一致才切换），避免 10s 轮询下红黄绿乱跳；
//   - 快照整体缓存 5s，同一集群的并发刷新用 singleflight 收敛为一次构建；
//   - 状态翻转记录写入 topology_events，用于展示持续时长、近 24h 翻转次数与变化历史；
//   - 活跃告警按 namespace / pod / service 等标签与节点关联。
//
// 快照是无状态实时计算的（除翻转历史与 5s 缓存外不持久化指标），
// 多副本部署时各副本结论最终一致；滞回计数按副本独立计数，是已知的简化。
package topology

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"opshub/internal/alerts"
	"opshub/internal/crypto"
	"opshub/internal/kube"
	"opshub/internal/store"
)

const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
	StatusBad      = "bad"
	StatusUnknown  = "unknown"

	snapshotTTL       = 5 * time.Second
	buildTimeout      = 30 * time.Second
	discoverTimeout   = 20 * time.Second
	stabilizeAfter    = 3 // 连续 3 次评估一致才翻转（10s 轮询约 30s）
	historyRetention  = 7 * 24 * time.Hour
	defaultTopY       = 72.0 // 给命名空间分组标题留出上方空间
	defaultColIngress = 40.0
	defaultColService = 360.0
	defaultColWorker  = 700.0
	defaultRowGap     = 148.0
)

func statusLabel(s string) string {
	switch s {
	case StatusOK:
		return "正常"
	case StatusDegraded:
		return "降级"
	case StatusBad:
		return "异常"
	default:
		return "未知"
	}
}

// PodBrief 是工作负载节点带出的 Pod 摘要，前端详情抽屉用它展示 Pod 状态并跳转日志/事件。
type PodBrief struct {
	Name       string     `json:"name"`
	Phase      string     `json:"phase"`
	Ready      bool       `json:"ready"`
	Restarts   int32      `json:"restarts"`
	Reason     string     `json:"reason,omitempty"`
	Detail     string     `json:"detail,omitempty"`
	Containers []string   `json:"containers,omitempty"`
	Since      *time.Time `json:"since,omitempty"`
}

// SAlert 是节点关联的活跃告警摘要。
type SAlert struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Severity string    `json:"severity"`
	StartsAt time.Time `json:"startsAt"`
}

// SChange 是一次状态翻转记录。
type SChange struct {
	At   time.Time `json:"at"`
	From string    `json:"from"`
	To   string    `json:"to"`
}

// SNode / SEdge 是快照里给前端渲染的结构，坐标已解析完成。
type SNode struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`     // k8s：自动发现；manual：手工维护
	Category   string     `json:"category"` // ingress / service / workload / manual
	Role       string     `json:"role"`
	Namespace  string     `json:"namespace,omitempty"`
	Status     string     `json:"status"` // ok / degraded / bad / unknown
	StatusText string     `json:"statusText"`
	Reasons    []string   `json:"reasons,omitempty"`
	Metrics    []Metric   `json:"metrics,omitempty"`
	Note       string     `json:"note,omitempty"`
	Since      *time.Time `json:"since,omitempty"` // 当前异常/降级状态的开始时间
	Pods       []PodBrief `json:"pods,omitempty"`
	Alerts     []SAlert   `json:"alerts,omitempty"`
	AlertCount int        `json:"alertCount,omitempty"`
	Flips24h   int        `json:"flips24h,omitempty"`
	History    []SChange  `json:"history,omitempty"`
	X          float64    `json:"x"`
	Y          float64    `json:"y"`
}

type Metric struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type SEdge struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	Relation string `json:"relation"`
	Kind     string `json:"kind"` // k8s / manual
}

type Snapshot struct {
	ClusterID   string    `json:"clusterId"`
	Nodes       []SNode   `json:"nodes"`
	Edges       []SEdge   `json:"edges"`
	GeneratedAt time.Time `json:"generatedAt"`
	Warnings    []string  `json:"warnings,omitempty"`
	Truncated   bool      `json:"truncated,omitempty"`
}

type cacheEntry struct {
	snap *Snapshot
	at   time.Time
}

type hysteresis struct {
	status    string
	candidate string
	count     int
}

type Builder struct {
	store *store.Store
	box   *crypto.Box
	now   func() time.Time

	mu     sync.Mutex
	cache  map[string]*cacheEntry
	streak map[string]*hysteresis
	gen    uint64 // Invalidate 递增，防止失效前开始的构建把旧结果写回缓存

	sf singleflight.Group

	// Silences 可选：返回当前生效的静默集合。注入后被静默的告警不再关联到节点，
	// 与「告警列表默认隐藏已静默告警」保持同一口径——静默的含义是「已知噪音」，
	// 不该只在列表里藏起来、却还在拓扑上挂红点。为 nil（单测、未注入）时不过滤。
	Silences func(context.Context) alerts.SilenceSet
}

func NewBuilder(st *store.Store, box *crypto.Box) *Builder {
	return &Builder{
		store:  st,
		box:    box,
		now:    time.Now,
		cache:  map[string]*cacheEntry{},
		streak: map[string]*hysteresis{},
	}
}

func (b *Builder) dsSecret(ds *store.DataSource) string {
	if b.box == nil || len(ds.SecretEnc) == 0 {
		return ""
	}
	plain, err := b.box.Decrypt(ds.SecretEnc)
	if err != nil {
		return ""
	}
	return string(plain)
}

// Invalidate 在拓扑配置保存后调用：清掉该集群的快照缓存与滞回计数。
func (b *Builder) Invalidate(clusterID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gen++
	delete(b.cache, clusterID)
	prefix := clusterID + "|"
	for k := range b.streak {
		if strings.HasPrefix(k, prefix) {
			delete(b.streak, k)
		}
	}
}

// Snapshot 返回集群当前的拓扑快照，5s 内的重复请求直接命中缓存；
// 缓存过期时并发到达的请求通过 singleflight 合并成一次构建，避免多个大屏同时轮询打爆 apiserver 与 VM。
func (b *Builder) Snapshot(ctx context.Context, clusterID string, kc *kube.Client) (*Snapshot, error) {
	if b.store == nil {
		return nil, errors.New("拓扑存储不可用")
	}
	now := b.now()
	b.mu.Lock()
	if e, ok := b.cache[clusterID]; ok && now.Sub(e.at) < snapshotTTL {
		b.mu.Unlock()
		return e.snap, nil
	}
	b.mu.Unlock()

	v, err, _ := b.sf.Do(clusterID, func() (any, error) {
		now2 := b.now()
		b.mu.Lock()
		if e, ok := b.cache[clusterID]; ok && now2.Sub(e.at) < snapshotTTL {
			b.mu.Unlock()
			return e.snap, nil
		}
		gen := b.gen
		b.mu.Unlock()

		// 构建不跟随首个请求的 ctx 取消（某个前端关页面不应拖垮其他等待者），只受固定超时约束
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
		defer cancel()
		snap, err := b.build(bctx, clusterID, kc, now2)
		if err != nil {
			return nil, err
		}
		b.mu.Lock()
		if b.gen == gen {
			// 缓存计时从构建「完成」时刻开始：K8s 发现 + 指标查询可能耗时十几秒，
			// 用开始时间的话缓存几乎立刻过期，每个请求都会重新触发一次构建。
			b.cache[clusterID] = &cacheEntry{snap: snap, at: b.now()}
		}
		b.mu.Unlock()
		return snap, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Snapshot), nil
}

func (b *Builder) build(ctx context.Context, clusterID string, kc *kube.Client, now time.Time) (*Snapshot, error) {
	doc, err := b.store.GetTopology(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{ClusterID: clusterID, GeneratedAt: now, Nodes: []SNode{}, Edges: []SEdge{}}

	// 1. K8s 自动发现
	if len(doc.Discovery.Namespaces) > 0 {
		if kc == nil {
			snap.Warnings = append(snap.Warnings, "集群客户端不可用，未执行自动发现")
		} else {
			dctx, cancel := context.WithTimeout(ctx, discoverTimeout)
			data, warns := discover(dctx, kc, doc.Discovery.Namespaces)
			cancel()
			snap.Warnings = append(snap.Warnings, warns...)
			if data != nil {
				anodes, aedges, truncated := buildK8sNodes(data)
				snap.Nodes = append(snap.Nodes, anodes...)
				snap.Edges = append(snap.Edges, aedges...)
				snap.Truncated = truncated
				if truncated {
					snap.Warnings = append(snap.Warnings, fmt.Sprintf("自动发现节点超过 %d 个，已截断；请缩小自动发现范围", maxAutoNodes))
				}
			}
		}
	}

	// 2. 手工节点：指标评估 + 滞回
	results := b.evaluateManual(ctx, doc.Nodes)
	for _, n := range doc.Nodes {
		res := results[n.ID]
		if res.status == "" {
			res.status, res.text = StatusUnknown, "暂无数据"
		}
		eff, pending := b.stabilize(clusterID, n.ID, res.status)
		text := res.text
		reasons := append([]string{}, res.reasons...)
		if pending {
			text = "状态确认中"
			reasons = append([]string{fmt.Sprintf("最新评估为「%s · %s」，连续 %d 次一致后切换", statusLabel(res.status), res.text, stabilizeAfter)}, reasons...)
		}
		role := n.Role
		if role == "" {
			role = "业务组件"
		}
		snap.Nodes = append(snap.Nodes, SNode{
			ID: n.ID, Name: n.Name, Kind: "manual", Category: "manual", Role: role,
			Status: eff, StatusText: text, Reasons: reasons, Metrics: res.metrics, Note: n.Note,
		})
	}

	// 3. 手工连线：两端节点都存在才画，悬空连线忽略
	allIDs := map[string]bool{}
	for _, n := range snap.Nodes {
		allIDs[n.ID] = true
	}
	have := map[string]bool{}
	for _, e := range snap.Edges {
		have[e.ID] = true
	}
	for _, e := range doc.Edges {
		if !allIDs[e.Source] || !allIDs[e.Target] || have[e.Source+"->"+e.Target] {
			continue
		}
		rel := e.Relation
		if rel == "" {
			rel = "调用"
		}
		id := e.Source + "->" + e.Target
		have[id] = true
		snap.Edges = append(snap.Edges, SEdge{ID: id, Source: e.Source, Target: e.Target, Relation: rel, Kind: "manual"})
	}

	// 4. 坐标：已保存的位置优先；自动节点的默认位置按类别分列，手工节点兜底排布
	colIdx := map[string]int{}
	manualIdx := 0
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if p, ok := doc.Positions[n.ID]; ok {
			n.X, n.Y = p.X, p.Y
			continue
		}
		if n.Kind == "k8s" {
			idx := colIdx[n.Category]
			colIdx[n.Category] = idx + 1
			switch n.Category {
			case "ingress":
				n.X, n.Y = defaultColIngress, defaultTopY+float64(idx)*defaultRowGap
			case "service":
				n.X, n.Y = defaultColService, defaultTopY+float64(idx)*defaultRowGap
			default:
				n.X, n.Y = defaultColWorker, defaultTopY+float64(idx)*defaultRowGap
			}
		} else {
			n.X, n.Y = 40+float64(manualIdx%3)*330, 480+float64(manualIdx/3)*defaultRowGap
			manualIdx++
		}
	}

	// 5. 状态变化历史（写翻转记录 + 回填持续时长）与活跃告警关联
	b.attachHistory(ctx, clusterID, snap, now)
	b.attachAlerts(ctx, clusterID, snap)
	return snap, nil
}

// attachHistory 读取最近 7 天的状态翻转事件，回填每个节点的翻转次数与历史，
// 并把本次快照里生效状态的变化幂等写入 topology_events。
func (b *Builder) attachHistory(ctx context.Context, clusterID string, snap *Snapshot, now time.Time) {
	if b.store == nil {
		return
	}
	events, err := b.store.ListTopologyEvents(ctx, clusterID, now.Add(-historyRetention), 2000)
	if err != nil {
		snap.Warnings = append(snap.Warnings, "读取状态变化历史失败: "+err.Error())
	}
	hist := map[string][]SChange{}
	flips := map[string]int{}
	cutoff := now.Add(-24 * time.Hour)
	for _, ev := range events {
		if ev.From == "" {
			continue // 首次观测基线不算翻转
		}
		if len(hist[ev.NodeID]) < 5 {
			hist[ev.NodeID] = append(hist[ev.NodeID], SChange{At: ev.At, From: ev.From, To: ev.To})
		}
		if !ev.At.Before(cutoff) && ev.From != ev.To {
			flips[ev.NodeID]++
		}
	}
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		h := hist[n.ID]
		f := flips[n.ID]
		if n.Status == StatusOK || n.Status == StatusDegraded || n.Status == StatusBad {
			prev, changed, err := b.store.RecordTopologyState(ctx, clusterID, n.ID, n.Name, n.Status)
			if err == nil && changed && prev != "" {
				h = append([]SChange{{At: now, From: prev, To: n.Status}}, h...)
				if len(h) > 5 {
					h = h[:5]
				}
				f++
			}
		}
		n.History, n.Flips24h = h, f
		if n.Since == nil && n.Status != StatusOK && n.Status != StatusUnknown {
			for _, c := range h {
				if c.To == n.Status {
					t := c.At
					n.Since = &t
					break
				}
			}
		}
	}
}

// attachAlerts 把平台告警中心里正在 firing 的告警按标签关联到节点：
//   - K8s 节点按 namespace + pod/deployment/service/ingress 名称匹配；
//   - 手工节点按告警标签值（如 job / service）与节点名称归一化后匹配；
//   - 告警带集群标签时先按集群名过滤，避免多个集群同命名空间互相串扰。
func (b *Builder) attachAlerts(ctx context.Context, clusterID string, snap *Snapshot) {
	if b.store == nil {
		return
	}
	clusterName := ""
	if c, err := b.store.GetCluster(ctx, clusterID); err == nil && c != nil {
		clusterName = c.Name
	}
	alerts, total, err := b.store.ListAlerts(ctx, store.AlertFilter{Status: "firing", Compact: true, Limit: 200})
	if err != nil || len(alerts) == 0 {
		return
	}
	// ListAlerts 单次最多 200 条：超出时明确告诉用户只关联了前 200 条，而不是静默漏掉。
	if total > len(alerts) {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("活跃告警共 %d 条，拓扑只关联了最近 %d 条", total, len(alerts)))
	}
	var suppressed func(*store.Alert) bool
	if b.Silences != nil {
		if set := b.Silences(ctx); len(set) > 0 {
			suppressed = func(a *store.Alert) bool { return set.Suppressed(a) != nil }
		}
	}
	attachAlerts(snap, alerts, clusterName, suppressed)
}

func attachAlerts(snap *Snapshot, alerts []*store.Alert, clusterName string, suppressed func(*store.Alert) bool) {
	nodePods := map[string]map[string]bool{}
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if len(n.Pods) == 0 {
			continue
		}
		m := make(map[string]bool, len(n.Pods))
		for _, p := range n.Pods {
			m[p.Name] = true
		}
		nodePods[n.ID] = m
	}
	for _, a := range alerts {
		if a == nil || a.Status != "firing" {
			continue
		}
		if suppressed != nil && suppressed(a) {
			continue
		}
		if c := alertLabel(a, "cluster", "k8s_cluster", "cluster_name"); c != "" && clusterName != "" && !clusterMatches(c, clusterName) {
			continue
		}
		ns := alertLabel(a, "namespace", "k8s_namespace", "exported_namespace")
		pod := alertLabel(a, "pod", "pod_name", "exported_pod")
		svc := alertLabel(a, "service", "service_name")
		deploy := alertLabel(a, "deployment", "deployment_name", "workload", "app", "app_name")
		ing := alertLabel(a, "ingress", "ingress_name")
		// 工作负载按名字匹配可能同时命中 api 与 api-v2（api-v2 以 api- 开头）：
		// 只归给名字最长、最具体的那个节点，否则一条告警会被重复计入多个节点。
		bestWL := ""
		if pod != "" || deploy != "" {
			for i := range snap.Nodes {
				n := &snap.Nodes[i]
				if n.Kind != "k8s" || n.Category != "workload" {
					continue
				}
				if ns != "" && n.Namespace != "" && ns != n.Namespace {
					continue
				}
				matched := pod != "" && (nodePods[n.ID][pod] || pod == n.Name || strings.HasPrefix(pod, n.Name+"-"))
				if !matched && deploy != "" {
					matched = deploy == n.Name || strings.HasPrefix(deploy, n.Name+"-")
				}
				if matched && len(n.Name) > len(bestWL) {
					bestWL = n.Name
				}
			}
		}
		for i := range snap.Nodes {
			n := &snap.Nodes[i]
			hit := false
			if n.Kind == "k8s" {
				if ns != "" && n.Namespace != "" && ns != n.Namespace {
					continue
				}
				switch n.Category {
				case "workload":
					hit = bestWL != "" && n.Name == bestWL
				case "service":
					hit = svc != "" && svc == n.Name
				case "ingress":
					hit = ing != "" && ing == n.Name
				}
			} else {
				hit = alertMatchesManual(a, n.Name)
			}
			if !hit {
				continue
			}
			n.AlertCount++
			if len(n.Alerts) < 5 {
				n.Alerts = append(n.Alerts, SAlert{ID: a.ID, Title: a.Title, Severity: a.Severity, StartsAt: a.StartsAt})
			}
		}
	}
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if len(n.Alerts) > 1 {
			sort.Slice(n.Alerts, func(i, j int) bool { return n.Alerts[i].StartsAt.After(n.Alerts[j].StartsAt) })
		}
	}
}

func alertLabel(a *store.Alert, keys ...string) string {
	for _, k := range keys {
		v, ok := a.Labels[k]
		if !ok || v == nil {
			continue
		}
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<no value>" {
			return s
		}
	}
	return ""
}

func clusterMatches(label, name string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	n := strings.ToLower(strings.TrimSpace(name))
	if l == "" || n == "" {
		return true
	}
	// 告警里的集群标签常带环境前缀（如 env-dev02 对集群名 dev02），
	// 只在分隔符边界上做后缀匹配：早先用双向 Contains，"dev" 会把 dev01/dev02 都吃掉。
	return l == n || hasTokenSuffix(l, n) || hasTokenSuffix(n, l)
}

func hasTokenSuffix(full, suffix string) bool {
	if len(full) <= len(suffix) || !strings.HasSuffix(full, suffix) {
		return false
	}
	head := full[:len(full)-len(suffix)]
	return strings.HasSuffix(head, "-") || strings.HasSuffix(head, "_")
}

func normNodeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer(" ", "", "-", "", "_", "", ".", "")
	return r.Replace(s)
}

func alertMatchesManual(a *store.Alert, nodeName string) bool {
	target := normNodeName(nodeName)
	if target == "" {
		return false
	}
	for k, v := range a.Labels {
		if k == "cluster" || k == "k8s_cluster" || k == "cluster_name" || k == "namespace" || k == "k8s_namespace" {
			continue
		}
		if v == nil {
			continue
		}
		if normNodeName(fmt.Sprint(v)) == target {
			return true
		}
	}
	return false
}

// stabilize 对状态翻转做滞回：新状态必须连续出现 stabilizeAfter 次才生效。
// 返回生效状态，以及「当前评估与生效状态不一致（确认中）」标记。
func (b *Builder) stabilize(clusterID, nodeID, evaluated string) (string, bool) {
	switch evaluated {
	case StatusOK, StatusDegraded, StatusBad:
	default:
		return evaluated, false // unknown 不参与滞回，避免没数据时一直停在旧状态
	}
	key := clusterID + "|" + nodeID
	b.mu.Lock()
	defer b.mu.Unlock()
	h, ok := b.streak[key]
	if !ok || h.status == "" {
		b.streak[key] = &hysteresis{status: evaluated}
		return evaluated, false
	}
	if evaluated == h.status {
		h.candidate, h.count = "", 0
		return h.status, false
	}
	if evaluated == h.candidate {
		h.count++
	} else {
		h.candidate, h.count = evaluated, 1
	}
	if h.count >= stabilizeAfter {
		h.status = evaluated
		h.candidate, h.count = "", 0
		return h.status, false
	}
	return h.status, true
}

// sortEdges 仅用于测试断言时的稳定顺序；快照输出本身保持构建顺序（自动在前、手工在后）。
func sortEdges(edges []SEdge) {
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
}
