package topology

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"opshub/internal/kube"
)

// maxAutoNodes 是单张拓扑里自动发现节点的上限：超过说明选中的命名空间太大，截图式展示已经不可读，
// 直接截断并给出告警，让使用者缩小发现范围，而不是把几百个节点塞进画布。
const maxAutoNodes = 120

// maxNodePods 是单个工作负载节点带出的 Pod 明细上限，只用于详情抽屉与日志跳转。
const maxNodePods = 20

type k8sData struct {
	ingresses    []networkingv1.Ingress
	services     []corev1.Service
	endpoints    []corev1.Endpoints
	pods         []corev1.Pod
	deployments  []appsv1.Deployment
	statefulSets []appsv1.StatefulSet
	daemonSets   []appsv1.DaemonSet
	replicaSets  []appsv1.ReplicaSet
}

// discover 只读取选中命名空间内的资源。改成按命名空间逐个 LIST（而不是集群级 LIST 后本地过滤），
// 权限只给了个别命名空间的 kubeconfig 也能用，apiserver 返回的数据量也少得多。
// 任何一类读取失败都保留其它结果并返回告警，不让一个失败类别拖垮整张拓扑。
func discover(ctx context.Context, kc *kube.Client, namespaces []string) (*k8sData, []string) {
	seenNS := map[string]bool{}
	nsList := make([]string, 0, len(namespaces))
	for _, n := range namespaces {
		if n == "" || seenNS[n] {
			continue
		}
		seenNS[n] = true
		nsList = append(nsList, n)
	}
	d := &k8sData{}
	var mu sync.Mutex
	warns := []string{}
	add := func(format string, args ...any) {
		mu.Lock()
		warns = append(warns, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	lockAppend := func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
	}

	var g errgroup.Group
	g.SetLimit(8)
	for _, ns := range nsList {
		ns := ns
		g.Go(func() error {
			list, err := kc.Typed.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 Ingress 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.ingresses = append(d.ingresses, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 Service 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.services = append(d.services, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.CoreV1().Endpoints(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 Endpoints 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.endpoints = append(d.endpoints, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 Pod 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.pods = append(d.pods, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 Deployment 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.deployments = append(d.deployments, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 StatefulSet 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.statefulSets = append(d.statefulSets, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.AppsV1().DaemonSets(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 DaemonSet 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.daemonSets = append(d.daemonSets, list.Items...) })
			return nil
		})
		g.Go(func() error {
			list, err := kc.Typed.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				add("读取命名空间 %s 的 ReplicaSet 失败: %v", ns, err)
				return nil
			}
			lockAppend(func() { d.replicaSets = append(d.replicaSets, list.Items...) })
			return nil
		})
	}
	_ = g.Wait()
	sort.Strings(warns)
	return d, warns
}

type wlInfo struct {
	id          string
	role        string
	ns          string
	name        string
	labels      map[string]string
	desired     int32
	ready       int32
	image       string
	selector    map[string]string
	condReasons []string
	condSince   *time.Time
}

func isWorkloadStatus(s string) bool {
	return s == StatusOK || s == StatusDegraded || s == StatusBad
}

// briefPod 把一个 Pod 压成节点卡片抽屉里展示的摘要：状态、原因、重启次数、容器列表与状态开始时间。
func briefPod(p *corev1.Pod) PodBrief {
	b := PodBrief{Name: p.Name, Phase: string(p.Status.Phase), Containers: make([]string, 0, len(p.Spec.Containers))}
	for _, c := range p.Spec.Containers {
		b.Containers = append(b.Containers, c.Name)
	}
	readyKnown := len(p.Status.ContainerStatuses) > 0
	allReady := readyKnown
	var restarts int32
	for _, cs := range p.Status.ContainerStatuses {
		restarts += cs.RestartCount
		if !cs.Ready {
			allReady = false
		}
	}
	b.Restarts = restarts
	if readyKnown {
		b.Ready = allReady && p.Status.Phase == corev1.PodRunning
	} else {
		b.Ready = p.Status.Phase == corev1.PodRunning
	}
	b.Reason, b.Detail = podIssue(p)
	b.Detail = truncateRunes(b.Detail, 160)
	if !b.Ready && b.Reason == "" {
		b.Reason = "未就绪"
	}
	b.Since = podSince(p)
	return b
}

// podIssue 提取最能说明 Pod 为什么不对的原因：容器 Waiting/Terminated 优先，其次 Pod 阶段与调度条件。
func podIssue(p *corev1.Pod) (string, string) {
	for _, cs := range p.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil {
			switch w.Reason {
			case "", "ContainerCreating", "PodInitializing":
				// 创建中的容器不当作故障原因，交给下面的阶段判断兜底
			default:
				return w.Reason, w.Message
			}
		}
		if t := cs.State.Terminated; t != nil && !(t.Reason == "Completed" && t.ExitCode == 0) {
			r := t.Reason
			if r == "" {
				r = fmt.Sprintf("ExitCode %d", t.ExitCode)
			}
			return r, t.Message
		}
	}
	switch p.Status.Phase {
	case corev1.PodPending:
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				if c.Reason == "Unschedulable" {
					return "调度失败", c.Message
				}
				if c.Reason != "" {
					return c.Reason, c.Message
				}
			}
		}
		if p.Status.Reason != "" {
			return p.Status.Reason, p.Status.Message
		}
		return "启动中", ""
	case corev1.PodFailed:
		if p.Status.Reason != "" {
			return p.Status.Reason, p.Status.Message
		}
		return "Failed", p.Status.Message
	case corev1.PodUnknown:
		return "节点失联", p.Status.Message
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionFalse {
			return "未就绪", c.Message
		}
	}
	return "", ""
}

// podSince 返回 Pod 进入当前不健康状态的时间：优先用 Ready/PodScheduled 条件的 lastTransitionTime。
func podSince(p *corev1.Pod) *time.Time {
	var since *time.Time
	set := func(t time.Time) {
		if t.IsZero() {
			return
		}
		if since == nil || t.Before(*since) {
			tt := t
			since = &tt
		}
	}
	for _, c := range p.Status.Conditions {
		if c.Status == corev1.ConditionFalse && (c.Type == corev1.PodReady || c.Type == corev1.PodScheduled) {
			set(c.LastTransitionTime.Time)
		}
	}
	if since == nil && (p.Status.Phase == corev1.PodPending || p.Status.Phase == corev1.PodFailed) {
		set(p.CreationTimestamp.Time)
	}
	return since
}

func depConditions(st appsv1.DeploymentStatus) (reasons []string, since *time.Time) {
	for _, c := range st.Conditions {
		if c.Status != corev1.ConditionFalse {
			continue
		}
		var label string
		switch c.Type {
		case appsv1.DeploymentAvailable:
			label = "Deployment 不可用"
		case appsv1.DeploymentProgressing:
			label = "滚动发布停滞"
		default:
			label = string(c.Type)
		}
		msg := strings.TrimSpace(c.Message)
		line := label
		if c.Reason != "" {
			line += "（" + c.Reason + "）"
		}
		if msg != "" {
			line += "：" + truncateRunes(msg, 100)
		}
		reasons = append(reasons, line)
		if t := c.LastTransitionTime.Time; !t.IsZero() && (since == nil || t.Before(*since)) {
			tt := t
			since = &tt
		}
	}
	return reasons, since
}

func condSince(conds []metav1.Condition) *time.Time {
	var since *time.Time
	for _, c := range conds {
		if c.Status != metav1.ConditionFalse {
			continue
		}
		if t := c.LastTransitionTime.Time; !t.IsZero() && (since == nil || t.Before(*since)) {
			tt := t
			since = &tt
		}
	}
	return since
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

func capStrings(list []string, max int) []string {
	if len(list) <= max {
		return list
	}
	out := append([]string{}, list[:max]...)
	out = append(out, fmt.Sprintf("等共 %d 项", len(list)))
	return out
}

// buildK8sNodes 是纯函数：把 API 读到的对象转成拓扑节点与边，便于单测。
// 返回的节点顺序固定为 Ingress → Service → 工作负载（各自按命名空间+名称排序）。
func buildK8sNodes(d *k8sData) ([]SNode, []SEdge, bool) {
	sort.Slice(d.services, func(i, j int) bool {
		return d.services[i].Namespace+"/"+d.services[i].Name < d.services[j].Namespace+"/"+d.services[j].Name
	})
	sort.Slice(d.ingresses, func(i, j int) bool {
		return d.ingresses[i].Namespace+"/"+d.ingresses[i].Name < d.ingresses[j].Namespace+"/"+d.ingresses[j].Name
	})

	// ReplicaSet → Deployment 归属，Pod 通过 ReplicaSet 反查工作负载
	rsOwner := map[string]string{}
	for _, rs := range d.replicaSets {
		for _, ref := range rs.OwnerReferences {
			if ref.Kind == "Deployment" {
				rsOwner[rs.Namespace+"/"+rs.Name] = ref.Name
				break
			}
		}
	}

	// 工作负载
	wls := make([]wlInfo, 0, len(d.deployments)+len(d.statefulSets)+len(d.daemonSets))
	for _, dep := range d.deployments {
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		condReasons, condSince := depConditions(dep.Status)
		wls = append(wls, wlInfo{
			id: "k8s:deploy:" + dep.Namespace + "/" + dep.Name, role: "Deployment", ns: dep.Namespace, name: dep.Name,
			labels: dep.Spec.Template.Labels, desired: desired, ready: dep.Status.ReadyReplicas,
			image: firstImage(dep.Spec.Template.Spec.Containers), condReasons: condReasons, condSince: condSince,
		})
	}
	for _, sts := range d.statefulSets {
		desired := int32(1)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		wls = append(wls, wlInfo{
			id: "k8s:sts:" + sts.Namespace + "/" + sts.Name, role: "StatefulSet", ns: sts.Namespace, name: sts.Name,
			labels: sts.Spec.Template.Labels, desired: desired, ready: sts.Status.ReadyReplicas,
			image: firstImage(sts.Spec.Template.Spec.Containers),
		})
	}
	for _, ds := range d.daemonSets {
		var conds []metav1.Condition
		for _, c := range ds.Status.Conditions {
			conds = append(conds, metav1.Condition{
				Type: string(c.Type), Status: metav1.ConditionStatus(c.Status), Reason: c.Reason, Message: c.Message, LastTransitionTime: c.LastTransitionTime,
			})
		}
		wls = append(wls, wlInfo{
			id: "k8s:ds:" + ds.Namespace + "/" + ds.Name, role: "DaemonSet", ns: ds.Namespace, name: ds.Name,
			labels: ds.Spec.Template.Labels, desired: ds.Status.DesiredNumberScheduled, ready: ds.Status.NumberReady,
			image: firstImage(ds.Spec.Template.Spec.Containers), condSince: condSince(conds),
		})
	}
	sort.Slice(wls, func(i, j int) bool {
		return wls[i].role+"/"+wls[i].ns+"/"+wls[i].name < wls[j].role+"/"+wls[j].ns+"/"+wls[j].name
	})
	wlByNS := map[string][]wlInfo{}
	for _, w := range wls {
		wlByNS[w.ns] = append(wlByNS[w.ns], w)
	}
	wlExists := map[string]bool{}
	for _, w := range wls {
		wlExists[w.id] = true
	}

	// Pod → 工作负载 ID，用于确认 Service 的端点最终落在哪个工作负载上
	podOwner := map[string]string{}
	for _, p := range d.pods {
		key := p.Namespace + "/" + p.Name
		for _, ref := range p.OwnerReferences {
			switch ref.Kind {
			case "ReplicaSet":
				if dep, ok := rsOwner[p.Namespace+"/"+ref.Name]; ok {
					podOwner[key] = "k8s:deploy:" + p.Namespace + "/" + dep
				}
			case "StatefulSet":
				podOwner[key] = "k8s:sts:" + p.Namespace + "/" + ref.Name
			case "DaemonSet":
				podOwner[key] = "k8s:ds:" + p.Namespace + "/" + ref.Name
			}
			if podOwner[key] != "" {
				break
			}
		}
	}
	// 工作负载 → Pod 明细（仅保留已发现工作负载下的 Pod）
	podByKey := map[string]*corev1.Pod{}
	podsByWl := map[string][]*corev1.Pod{}
	for i := range d.pods {
		p := &d.pods[i]
		key := p.Namespace + "/" + p.Name
		podByKey[key] = p
		if wl := podOwner[key]; wl != "" && wlExists[wl] {
			podsByWl[wl] = append(podsByWl[wl], p)
		}
	}

	epBySvc := map[string]*corev1.Endpoints{}
	for i := range d.endpoints {
		ep := &d.endpoints[i]
		epBySvc[ep.Namespace+"/"+ep.Name] = ep
	}

	svcIDs := map[string]bool{}
	for _, s := range d.services {
		svcIDs["k8s:svc:"+s.Namespace+"/"+s.Name] = true
	}

	nodes := make([]SNode, 0, len(d.ingresses)+len(d.services)+len(wls))
	edges := make([]SEdge, 0)

	// Ingress
	for _, ing := range d.ingresses {
		id := "k8s:ing:" + ing.Namespace + "/" + ing.Name
		backends := ingressBackends(&ing)
		hosts := []string{}
		for _, r := range ing.Spec.Rules {
			if r.Host != "" {
				hosts = append(hosts, r.Host)
			}
		}
		missing := 0
		for _, b := range backends {
			target := "k8s:svc:" + ing.Namespace + "/" + b
			if svcIDs[target] {
				edges = append(edges, SEdge{ID: id + "->" + target, Source: id, Target: target, Relation: "路由", Kind: "k8s"})
			} else {
				missing++
			}
		}
		status, text := StatusOK, "后端正常"
		reasons := []string{}
		switch {
		case len(backends) == 0:
			status, text = StatusUnknown, "未配置后端"
		case missing > 0:
			status, text = StatusDegraded, fmt.Sprintf("%d 个后端服务不存在", missing)
			reasons = append(reasons, "引用的 Service 不在自动发现范围或已被删除")
		}
		hostVal := strings.Join(hosts, ", ")
		if hostVal == "" {
			hostVal = "*"
		}
		metrics := []Metric{{Label: "后端服务", Value: fmt.Sprintf("%d", len(backends))}, {Label: "域名", Value: hostVal}}
		nodes = append(nodes, SNode{ID: id, Name: ing.Name, Kind: "k8s", Category: "ingress", Role: "Ingress 路由", Namespace: ing.Namespace,
			Status: status, StatusText: text, Reasons: reasons, Metrics: metrics})
	}

	// Service
	for _, s := range d.services {
		id := "k8s:svc:" + s.Namespace + "/" + s.Name
		ready, notReady := 0, 0
		owners := map[string]bool{}
		epReasons := []string{}
		var epSince *time.Time
		seenNotReady := map[string]bool{}
		if ep := epBySvc[s.Namespace+"/"+s.Name]; ep != nil {
			for _, sub := range ep.Subsets {
				ready += len(sub.Addresses)
				notReady += len(sub.NotReadyAddresses)
				for _, addr := range sub.Addresses {
					if addr.TargetRef != nil && addr.TargetRef.Kind == "Pod" {
						if w := podOwner[s.Namespace+"/"+addr.TargetRef.Name]; w != "" {
							owners[w] = true
						}
					}
				}
				for _, addr := range sub.NotReadyAddresses {
					ref := addr.TargetRef
					if ref == nil || ref.Kind != "Pod" || seenNotReady[ref.Name] {
						continue
					}
					seenNotReady[ref.Name] = true
					p := podByKey[s.Namespace+"/"+ref.Name]
					if p == nil {
						continue
					}
					b := briefPod(p)
					line := "未就绪 Pod " + p.Name
					if b.Reason != "" {
						line += "：" + b.Reason
					}
					if b.Restarts > 0 {
						line += fmt.Sprintf("（重启 %d 次）", b.Restarts)
					}
					epReasons = append(epReasons, line)
					if b.Since != nil && (epSince == nil || b.Since.Before(*epSince)) {
						t := *b.Since
						epSince = &t
					}
				}
			}
		}
		status, text, reasons := StatusOK, "后端就绪", []string{}
		if len(s.Spec.Selector) == 0 {
			status, text = StatusUnknown, "未配置选择器"
		} else if ready == 0 && notReady == 0 {
			status, text = StatusBad, "无就绪后端"
			reasons = append(reasons, "Service 选择器没有匹配到任何 Pod")
		} else if ready == 0 {
			status, text = StatusBad, fmt.Sprintf("无就绪后端（%d 个未就绪）", notReady)
			reasons = append(reasons, "端点存在但全部未就绪，检查 Pod 就绪探针与容器状态")
		} else if notReady > 0 {
			status, text = StatusDegraded, fmt.Sprintf("部分后端未就绪（%d/%d）", ready, ready+notReady)
			reasons = append(reasons, "部分端点未就绪，容量下降")
		}
		if status != StatusOK && status != StatusUnknown {
			sort.Strings(epReasons)
			reasons = append(reasons, epReasons...)
		} else {
			epSince = nil
		}
		portVal := "—"
		if len(s.Spec.Ports) > 0 {
			portVal = portText(s.Spec.Ports)
		}
		metrics := []Metric{{Label: "后端", Value: fmt.Sprintf("%d/%d", ready, ready+notReady)}, {Label: "端口", Value: portVal}}
		sn := SNode{ID: id, Name: s.Name, Kind: "k8s", Category: "service", Role: "Service", Namespace: s.Namespace,
			Status: status, StatusText: text, Reasons: capStrings(reasons, 5), Metrics: metrics}
		if status != StatusOK && status != StatusUnknown && epSince != nil {
			sn.Since = epSince
		}
		nodes = append(nodes, sn)

		if len(s.Spec.Selector) == 0 {
			continue
		}
		// 关系来源：① 就绪端点所在的工作负载；② 选择器与工作负载模板标签匹配（缩容到 0 时也能保留关系）
		linked := map[string]bool{}
		for w := range owners {
			linked[w] = true
		}
		for _, w := range wlByNS[s.Namespace] {
			if selectorMatches(s.Spec.Selector, w.labels) {
				linked[w.id] = true
			}
		}
		linkedIDs := make([]string, 0, len(linked))
		for w := range linked {
			linkedIDs = append(linkedIDs, w)
		}
		sort.Strings(linkedIDs)
		for _, w := range linkedIDs {
			edges = append(edges, SEdge{ID: id + "->" + w, Source: id, Target: w, Relation: "转发", Kind: "k8s"})
		}
	}

	// 工作负载
	for _, w := range wls {
		status, text, reasons := StatusOK, "副本就绪", []string{}
		switch {
		case w.desired == 0:
			status, text = StatusUnknown, "已缩容为 0"
		case w.ready >= w.desired:
			// desired 对 DaemonSet 是应调度数，ready 可能略多（滚动更新），都算正常
			status, text = StatusOK, fmt.Sprintf("就绪 %d/%d", w.ready, w.desired)
		case w.ready == 0:
			status, text = StatusBad, fmt.Sprintf("无就绪副本（0/%d）", w.desired)
			reasons = append(reasons, "所有副本不可用，检查 Pod 状态、事件与镜像拉取")
		default:
			status, text = StatusDegraded, fmt.Sprintf("部分副本就绪（%d/%d）", w.ready, w.desired)
			reasons = append(reasons, "可用副本少于期望副本")
		}

		// Pod 明细：未就绪的排前面，方便抽屉里一眼看到有问题的 Pod
		rawPods := podsByWl[w.id]
		briefs := make([]PodBrief, 0, len(rawPods))
		var restarts int32
		for _, p := range rawPods {
			b := briefPod(p)
			restarts += b.Restarts
			briefs = append(briefs, b)
		}
		sort.SliceStable(briefs, func(i, j int) bool {
			if briefs[i].Ready != briefs[j].Ready {
				return !briefs[i].Ready
			}
			return briefs[i].Name < briefs[j].Name
		})

		var since *time.Time
		primary := ""
		if status != StatusOK && status != StatusUnknown {
			// 1) Deployment 自身 condition（最准确反映不可用开始时间）
			if w.condSince != nil {
				t := *w.condSince
				since = &t
			}
			podReasons := make([]string, 0)
			// 2) 按原因聚合未就绪 Pod：CrashLoopBackOff / 镜像拉取失败 / 调度失败 / OOMKilled ...
			type group struct {
				reason   string
				count    int
				restarts int32
				sample   string
				detail   string
			}
			groups := map[string]*group{}
			for _, b := range briefs {
				if b.Ready || b.Reason == "" {
					continue
				}
				if b.Since != nil && (since == nil || b.Since.Before(*since)) {
					t := *b.Since
					since = &t
				}
				g := groups[b.Reason]
				if g == nil {
					g = &group{reason: b.Reason, sample: b.Name, detail: b.Detail}
					groups[b.Reason] = g
				}
				g.count++
				g.restarts += b.Restarts
			}
			if len(groups) > 0 {
				list := make([]*group, 0, len(groups))
				for _, g := range groups {
					list = append(list, g)
				}
				sort.Slice(list, func(i, j int) bool {
					if list[i].count != list[j].count {
						return list[i].count > list[j].count
					}
					return list[i].reason < list[j].reason
				})
				if primary == "" {
					primary = list[0].reason
				}
				for _, g := range list {
					line := fmt.Sprintf("%s：%d 个 Pod", g.reason, g.count)
					if g.restarts > 0 {
						line += fmt.Sprintf("，累计重启 %d 次", g.restarts)
					}
					if g.sample != "" {
						line += "（如 " + g.sample + "）"
					}
					podReasons = append(podReasons, line)
					if g.detail != "" {
						podReasons = append(podReasons, fmt.Sprintf("%s 详情：%s", g.reason, g.detail))
					}
				}
			}
			// 3) Deployment condition 原因放最前，再拼 Pod 原因
			reasons = append(append([]string{}, w.condReasons...), podReasons...)
			if len(reasons) == 0 {
				if status == StatusBad {
					reasons = append(reasons, "所有副本不可用，检查 Pod 状态、事件与镜像拉取")
				} else {
					reasons = append(reasons, "可用副本少于期望副本")
				}
			}
			if primary != "" {
				text += " · " + primary
			}
		}

		notReady := w.desired - w.ready
		if notReady < 0 {
			notReady = 0
		}
		metrics := []Metric{
			{Label: "副本", Value: fmt.Sprintf("%d/%d", w.ready, w.desired)},
			{Label: "未就绪", Value: fmt.Sprintf("%d", notReady)},
			{Label: "重启", Value: fmt.Sprintf("%d", restarts)},
		}
		if len(briefs) > maxNodePods {
			briefs = briefs[:maxNodePods]
		}
		sn := SNode{ID: w.id, Name: w.name, Kind: "k8s", Category: "workload", Role: w.role, Namespace: w.ns,
			Status: status, StatusText: text, Reasons: capStrings(reasons, 6), Metrics: metrics, Pods: briefs}
		if status != StatusOK && status != StatusUnknown && since != nil {
			sn.Since = since
		}
		nodes = append(nodes, sn)
	}

	// 截断保护：优先保留入口与服务，工作负载按名称截断
	truncated := false
	if len(nodes) > maxAutoNodes {
		truncated = true
		keep := nodes[:maxAutoNodes]
		kept := map[string]bool{}
		for _, n := range keep {
			kept[n.ID] = true
		}
		keptEdges := make([]SEdge, 0, len(edges))
		for _, e := range edges {
			if kept[e.Source] && kept[e.Target] {
				keptEdges = append(keptEdges, e)
			}
		}
		nodes, edges = keep, keptEdges
	}
	return nodes, edges, truncated
}

func firstImage(cs []corev1.Container) string {
	if len(cs) == 0 {
		return ""
	}
	return cs[0].Image
}

func shortImage(image string) string {
	if image == "" {
		return ""
	}
	if i := strings.LastIndex(image, "/"); i >= 0 {
		image = image[i+1:]
	}
	r := []rune(image)
	if len(r) > 24 {
		return string(r[:22]) + "…"
	}
	return image
}

func portText(ports []corev1.ServicePort) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		if p.Port == 0 {
			continue
		}
		proto := string(p.Protocol)
		if proto == "" {
			proto = "TCP"
		}
		parts = append(parts, fmt.Sprintf("%d/%s", p.Port, proto))
	}
	if len(parts) == 0 {
		return "—"
	}
	if len(parts) > 2 {
		return strings.Join(parts[:2], ", ") + "…"
	}
	return strings.Join(parts, ", ")
}

func selectorMatches(selector, labels map[string]string) bool {
	if len(selector) == 0 || len(labels) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func ingressBackends(ing *networkingv1.Ingress) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(svc *networkingv1.IngressServiceBackend) {
		if svc != nil && svc.Name != "" && !seen[svc.Name] {
			seen[svc.Name] = true
			out = append(out, svc.Name)
		}
	}
	if ing.Spec.DefaultBackend != nil {
		add(ing.Spec.DefaultBackend.Service)
	}
	for _, r := range ing.Spec.Rules {
		if r.HTTP == nil {
			continue
		}
		for _, p := range r.HTTP.Paths {
			add(p.Backend.Service)
		}
	}
	sort.Strings(out)
	return out
}
