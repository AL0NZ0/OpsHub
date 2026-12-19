package topology

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"opshub/internal/datasource"
	"opshub/internal/store"
)

func TestNormalizeDoc(t *testing.T) {
	doc := &store.TopologyDoc{
		Discovery: store.TopologyDiscovery{Namespaces: []string{" default ", "default", "", "monitoring"}},
		Nodes: []store.TopologyNode{
			{ID: "gw", Name: " LLM Gateway ", Role: "网关", Metric: &store.TopologyMetric{DatasourceID: "ds1", Selector: ` job="gw" `}},
			{ID: "kb", Name: "知识库", Role: "存储"}, // 未绑定指标
		},
		Edges: []store.TopologyEdge{
			{Source: "gw", Target: "kb", Relation: ""},
			{Source: "gw", Target: "kb", Relation: "重复"}, // 重复边，忽略
			{Source: "gw", Target: "k8s:svc:default/web", Relation: "调用"},
		},
		Positions: map[string]store.TopologyPos{
			"gw":                  {X: 10.123, Y: 20},
			"k8s:svc:default/web": {X: 400, Y: 100},
			"ghost":               {X: 1, Y: 1}, // 不存在的节点坐标被丢弃
		},
	}
	if err := NormalizeDoc(doc); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(doc.Discovery.Namespaces) != 2 || doc.Discovery.Namespaces[0] != "default" || doc.Discovery.Namespaces[1] != "monitoring" {
		t.Fatalf("namespaces not normalized: %v", doc.Discovery.Namespaces)
	}
	if doc.Nodes[0].Name != "LLM Gateway" || doc.Nodes[0].Metric.Selector != `job="gw"` {
		t.Fatalf("node not trimmed: %+v", doc.Nodes[0])
	}
	if doc.Nodes[1].Metric != nil {
		t.Fatalf("empty metric binding should be dropped")
	}
	if len(doc.Edges) != 2 || doc.Edges[0].Relation != "调用" || doc.Edges[1].Target != "k8s:svc:default/web" {
		t.Fatalf("edges not normalized: %+v", doc.Edges)
	}
	if doc.Positions["gw"].X != 10.1 || len(doc.Positions) != 2 {
		t.Fatalf("positions not normalized: %+v", doc.Positions)
	}

	bad := []*store.TopologyDoc{
		{Nodes: []store.TopologyNode{{ID: "a", Name: ""}}},
		{Nodes: []store.TopologyNode{{ID: "a", Name: "A"}, {ID: "a", Name: "B"}}},
		{Nodes: []store.TopologyNode{{ID: "k8s:svc:x/y", Name: "A"}}},
		{Nodes: []store.TopologyNode{{ID: "a", Name: "A", Metric: &store.TopologyMetric{Selector: `job="x"`}}}}, // 缺数据源
		{Nodes: []store.TopologyNode{{ID: "a", Name: "A"}}, Edges: []store.TopologyEdge{{Source: "a", Target: "a"}}},
		{Discovery: store.TopologyDiscovery{Namespaces: []string{"Bad NS"}}},
	}
	for i, d := range bad {
		if err := NormalizeDoc(d); err == nil {
			t.Fatalf("case %d: expected error", i)
		}
	}
}

func TestQueriesFor(t *testing.T) {
	q := queriesFor(&store.TopologyMetric{DatasourceID: "ds", Selector: `job="gw"`})
	if !strings.Contains(q.req, `http_requests_total{job="gw"}[30s]`) || !strings.Contains(q.errRate, `status=~"5.."`) {
		t.Fatalf("default exprs wrong: %+v", q)
	}
	if !strings.Contains(q.latency, "histogram_quantile(0.95") || q.health != `max(up{job="gw"})` {
		t.Fatalf("default exprs wrong: %+v", q)
	}
	custom := queriesFor(&store.TopologyMetric{DatasourceID: "ds", Selector: `job="gw"`, RequestExpr: "sum(x)", HealthExpr: ""})
	if custom.req != "sum(x)" || custom.health != `max(up{job="gw"})` {
		t.Fatalf("override wrong: %+v", custom)
	}
	empty := queriesFor(&store.TopologyMetric{DatasourceID: "ds", HealthExpr: "up"})
	if empty.req != "" || empty.health != "up" {
		t.Fatalf("selector empty should only keep explicit expr: %+v", empty)
	}
}

func TestJudgeMetrics(t *testing.T) {
	// 健康检查失败直接异常，即便有流量
	r := judgeMetrics(metricValues{hasHealth: true, health: 0, hasRequest: true, request: 5, hasError: true, errorRate: 0})
	if r.status != StatusBad || !strings.Contains(r.text, "健康检查") {
		t.Fatalf("health down: %+v", r)
	}
	// 错误率 25% → 异常
	r = judgeMetrics(metricValues{hasRequest: true, request: 100, hasError: true, errorRate: 25, hasLatency: true, latency: 0.08})
	if r.status != StatusBad || !strings.Contains(r.reasons[0], "25.0%") {
		t.Fatalf("high error rate: %+v", r)
	}
	// 错误率 8% → 降级
	r = judgeMetrics(metricValues{hasRequest: true, request: 100, hasError: true, errorRate: 8, hasHealth: true, health: 1})
	if r.status != StatusDegraded {
		t.Fatalf("degraded: %+v", r)
	}
	// 正常：请求、成功率、P95 都有
	r = judgeMetrics(metricValues{hasRequest: true, request: 12.5, hasError: true, errorRate: 0.1, hasLatency: true, latency: 0.086, hasHealth: true, health: 1})
	if r.status != StatusOK || len(r.metrics) != 3 {
		t.Fatalf("ok: %+v", r)
	}
	labels := []string{r.metrics[0].Label, r.metrics[1].Label, r.metrics[2].Label}
	if strings.Join(labels, ",") != "请求量,成功率,P95" {
		t.Fatalf("metric labels: %v", r.metrics)
	}
	if r.metrics[1].Value != "99.2%" || r.metrics[2].Value != "86.0 ms" {
		t.Fatalf("metric formatting: %+v", r.metrics)
	}
	// 没有任何信号 → 未知
	r = judgeMetrics(metricValues{})
	if r.status != StatusUnknown {
		t.Fatalf("no data should be unknown: %+v", r)
	}
	// 只有 up 指标可用（无请求量）→ 正常，卡片显示健康检查
	r = judgeMetrics(metricValues{hasHealth: true, health: 1, hasError: true})
	if r.status != StatusOK || r.metrics[0].Label != "健康检查" {
		t.Fatalf("health only: %+v", r)
	}
}

func TestStabilizeHysteresis(t *testing.T) {
	b := NewBuilder(nil, nil)
	seq := []struct {
		eval    string
		want    string
		pending bool
	}{
		{StatusOK, StatusOK, false},
		{StatusBad, StatusOK, true},
		{StatusBad, StatusOK, true},
		{StatusBad, StatusBad, false},
		{StatusUnknown, StatusUnknown, false}, // 未知直接返回，不改变已生效状态
		{StatusOK, StatusBad, true},           // 失效状态仍是 bad，恢复也要连续确认
		{StatusOK, StatusBad, true},
		{StatusOK, StatusOK, false},
	}
	for i, s := range seq {
		got, pending := b.stabilize("c1", "n1", s.eval)
		if got != s.want || pending != s.pending {
			t.Fatalf("step %d eval=%s got=%s pending=%v want=%s/%v", i, s.eval, got, pending, s.want, s.pending)
		}
	}
	// 中间穿插一次回弹会清零计数
	b.Invalidate("c1")
	for _, s := range []string{StatusOK, StatusBad, StatusBad, StatusOK, StatusBad, StatusBad} {
		got, _ := b.stabilize("c1", "n1", s)
		if got != StatusOK {
			t.Fatalf("should stay ok while flapping, got %s", got)
		}
	}
}

func TestEvaluateManualNode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		val := "0"
		switch {
		case strings.Contains(q, "http_requests_total") && strings.Contains(q, `status=~"5.."`):
			val = "8" // 错误请求速率
		case strings.Contains(q, "http_requests_total"):
			val = "100"
		case strings.Contains(q, "histogram_quantile"):
			val = "0.123"
		case strings.Contains(q, "up{"):
			val = "1"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,` + `"` + val + `"` + `]}]}}`))
	}))
	defer srv.Close()

	cli := datasource.NewPromClient(&store.DataSource{URL: srv.URL}, "")
	res := evaluateManualNode(context.Background(), cli, queriesFor(&store.TopologyMetric{DatasourceID: "ds", Selector: `job="gw"`}), time.Unix(1700000000, 0))
	if res.status != StatusDegraded {
		t.Fatalf("expected degraded (8%% error), got %+v", res)
	}
	if len(res.metrics) != 3 || res.metrics[0].Value != "100/s" {
		t.Fatalf("unexpected metrics: %+v", res.metrics)
	}

	// 查询返回空结果 → 未知
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer emptySrv.Close()
	cli2 := datasource.NewPromClient(&store.DataSource{URL: emptySrv.URL}, "")
	res = evaluateManualNode(context.Background(), cli2, queriesFor(&store.TopologyMetric{DatasourceID: "ds", Selector: `job="gw"`}), time.Unix(1700000000, 0))
	// 错误率查询成功（空结果为 0），健康检查与请求量均无数据 → 未知
	if res.status != StatusUnknown {
		t.Fatalf("expected unknown on empty data, got %+v", res)
	}

	// 查询报错 → 未知并暴露错误文本
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"parse error"}`))
	}))
	defer errSrv.Close()
	cli3 := datasource.NewPromClient(&store.DataSource{URL: errSrv.URL}, "")
	res = evaluateManualNode(context.Background(), cli3, nodeQueries{dsID: "ds", req: "bad("}, time.Unix(1700000000, 0))
	if res.status != StatusUnknown || len(res.reasons) == 0 {
		t.Fatalf("expected unknown with reason on query error, got %+v", res)
	}
}

func TestBuildK8sNodes(t *testing.T) {
	replicas := int32(2)
	d := &k8sData{
		ingresses: []networkingv1.Ingress{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
			Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
				Host: "web.example.com",
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
					Path: "/",
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
						Name: "web", Port: networkingv1.ServiceBackendPort{Number: 80},
					}},
				}, {
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
						Name: "missing", Port: networkingv1.ServiceBackendPort{Number: 80},
					}},
				}}}},
			}}},
		}},
		services: []corev1.Service{
			{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
				Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}, Ports: []corev1.ServicePort{{Port: 80, Protocol: corev1.ProtocolTCP}}},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "external"},
				Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName},
			},
		},
		endpoints: []corev1.Endpoints{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
			Subsets: []corev1.EndpointSubset{{
				Addresses:         []corev1.EndpointAddress{{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "web-abc"}}},
				NotReadyAddresses: []corev1.EndpointAddress{},
			}},
		}},
		deployments: []appsv1.Deployment{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: "registry.example.com/team/web:v1"}}}},
			},
			Status: appsv1.DeploymentStatus{ReadyReplicas: 1},
		}},
		replicaSets: []appsv1.ReplicaSet{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web-rs", OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "web"}}},
		}},
		pods: []corev1.Pod{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web-abc", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs"}}},
		}},
	}
	nodes, edges, truncated := buildK8sNodes(d)
	if truncated {
		t.Fatalf("should not truncate")
	}
	byID := map[string]SNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	ing, ok := byID["k8s:ing:default/web"]
	if !ok || ing.Status != StatusDegraded || !strings.Contains(ing.StatusText, "1 个后端服务不存在") {
		t.Fatalf("ingress node wrong: %+v", ing)
	}
	if svc := byID["k8s:svc:default/web"]; svc.Status != StatusOK || svc.Metrics[0].Value != "1/1" {
		t.Fatalf("web service wrong: %+v", svc)
	}
	if ext := byID["k8s:svc:default/external"]; ext.Status != StatusUnknown || ext.StatusText != "未配置选择器" {
		t.Fatalf("external service wrong: %+v", ext)
	}
	dep := byID["k8s:deploy:default/web"]
	if dep.Status != StatusDegraded || dep.Metrics[0].Value != "1/2" || dep.Metrics[1].Value != "1" {
		t.Fatalf("deployment wrong: %+v", dep)
	}
	edgeSet := map[string]bool{}
	for _, e := range edges {
		edgeSet[e.ID] = true
	}
	if !edgeSet["k8s:ing:default/web->k8s:svc:default/web"] || !edgeSet["k8s:svc:default/web->k8s:deploy:default/web"] {
		t.Fatalf("missing edges: %v", edgeSet)
	}
	if edgeSet["k8s:svc:default/external->k8s:deploy:default/web"] {
		t.Fatalf("headless/external service without selector must not link workloads")
	}
}

func TestBuildK8sNodesCrashLoopReason(t *testing.T) {
	replicas := int32(2)
	started := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	d := &k8sData{
		deployments: []appsv1.Deployment{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "api"},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "api"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "registry/api:v2"}}}},
			},
			Status: appsv1.DeploymentStatus{
				ReadyReplicas: 0,
				Conditions: []appsv1.DeploymentCondition{{
					Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, Reason: "MinimumReplicasUnavailable",
					Message: "Deployment does not have minimum availability.", LastTransitionTime: started,
				}},
			},
		}},
		replicaSets: []appsv1.ReplicaSet{{ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "api-rs", OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "api"}}}}},
		pods: []corev1.Pod{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "api-abc", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "api-rs"}}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api"}}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: started,
				}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "api", Ready: false, RestartCount: 5,
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off 5m0s restarting failed container"}},
				}},
			},
		}},
	}
	d.deployments[0].Status.Replicas = 2
	pending := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "api-pending", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "api-rs"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
				Message: "0/3 nodes are available: 3 Insufficient cpu.", LastTransitionTime: started,
			}},
		},
	}
	// pending 的 Pod 属于旧 ReplicaSet 时无法反查 Deployment；挂到同一 rs 上验证多原因聚合
	d.pods = append(d.pods, pending)

	nodes, _, _ := buildK8sNodes(d)
	var dep SNode
	for _, n := range nodes {
		if n.ID == "k8s:deploy:prod/api" {
			dep = n
		}
	}
	if dep.Status != StatusBad {
		t.Fatalf("want bad, got %+v", dep)
	}
	if !strings.Contains(dep.StatusText, "CrashLoopBackOff") {
		t.Fatalf("statusText should carry primary reason: %q", dep.StatusText)
	}
	joined := strings.Join(dep.Reasons, " | ")
	if !strings.Contains(joined, "CrashLoopBackOff：1 个 Pod，累计重启 5 次") || !strings.Contains(joined, "调度失败：1 个 Pod") {
		t.Fatalf("reasons should explain pod issues: %s", joined)
	}
	if !strings.Contains(joined, "Deployment 不可用") {
		t.Fatalf("reasons should include deployment condition: %s", joined)
	}
	if dep.Since == nil || dep.Since.After(time.Now().Add(-9*time.Minute)) {
		t.Fatalf("since should come from condition lastTransitionTime: %v", dep.Since)
	}
	if len(dep.Pods) != 2 || dep.Pods[0].Ready {
		t.Fatalf("pods should be listed with unready first: %+v", dep.Pods)
	}
	if dep.Metrics[1].Value != "2" || dep.Metrics[2].Value != "5" {
		t.Fatalf("metrics wrong: %+v", dep.Metrics)
	}
}

func TestBriefPodUnschedulable(t *testing.T) {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "slow"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
				Message: "0/2 nodes are available: insufficient memory", LastTransitionTime: metav1.NewTime(time.Unix(1700000000, 0)),
			}},
		},
	}
	b := briefPod(p)
	if b.Ready || b.Reason != "调度失败" || !strings.Contains(b.Detail, "insufficient memory") || b.Since == nil {
		t.Fatalf("unexpected brief: %+v", b)
	}
	if len(b.Containers) != 1 || b.Containers[0] != "app" {
		t.Fatalf("containers wrong: %+v", b.Containers)
	}
	// OOMKilled
	oom := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "oom"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: false, RestartCount: 3,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}},
		},
	}
	if b := briefPod(oom); b.Reason != "OOMKilled" || b.Restarts != 3 || b.Ready {
		t.Fatalf("oom brief wrong: %+v", b)
	}
}

func TestAttachAlerts(t *testing.T) {
	now := time.Now()
	snap := &Snapshot{Nodes: []SNode{
		{ID: "k8s:deploy:default/api", Kind: "k8s", Category: "workload", Namespace: "default", Name: "api",
			Pods: []PodBrief{{Name: "api-7d9f-x2k"}}},
		{ID: "k8s:svc:default/api", Kind: "k8s", Category: "service", Namespace: "default", Name: "api"},
		{ID: "gw", Kind: "manual", Category: "manual", Name: "LLM Gateway"},
	}}
	alerts := []*store.Alert{
		{ID: "1", Status: "firing", Title: "Pod CrashLoop", Severity: "critical", StartsAt: now,
			Labels: map[string]any{"cluster": "dev02", "namespace": "default", "pod": "api-7d9f-x2k"}},
		{ID: "2", Status: "firing", Title: "High 5xx", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"cluster": "dev02", "namespace": "default", "service": "api"}},
		{ID: "3", Status: "firing", Title: "Other cluster", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"cluster": "online01", "namespace": "default", "pod": "api-7d9f-x2k"}},
		{ID: "4", Status: "firing", Title: "Gateway slow", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"job": "llm-gateway"}},
		{ID: "5", Status: "resolved", Title: "Resolved", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"namespace": "default", "pod": "api-7d9f-x2k"}},
	}
	attachAlerts(snap, alerts, "env-dev02", nil)
	byID := map[string]SNode{}
	for _, n := range snap.Nodes {
		byID[n.ID] = n
	}
	if byID["k8s:deploy:default/api"].AlertCount != 1 || byID["k8s:deploy:default/api"].Alerts[0].ID != "1" {
		t.Fatalf("workload alerts wrong: %+v", byID["k8s:deploy:default/api"].Alerts)
	}
	if byID["k8s:svc:default/api"].AlertCount != 1 || byID["k8s:svc:default/api"].Alerts[0].ID != "2" {
		t.Fatalf("service alerts wrong: %+v", byID["k8s:svc:default/api"].Alerts)
	}
	if byID["gw"].AlertCount != 1 || byID["gw"].Alerts[0].ID != "4" {
		t.Fatalf("manual alerts wrong: %+v", byID["gw"].Alerts)
	}
}

// 前缀匹配必须停在分隔符边界上：节点 api 不能把 api-v2 的工作负载告警也吃进来，
// 集群标签同理——dev 不能匹配 dev01/dev02，只认完全相等或 - / _ 分隔的后缀。
func TestAttachAlertsBoundaries(t *testing.T) {
	now := time.Now()
	snap := &Snapshot{Nodes: []SNode{
		{ID: "k8s:deploy:default/api", Kind: "k8s", Category: "workload", Namespace: "default", Name: "api"},
		{ID: "k8s:deploy:default/api-v2", Kind: "k8s", Category: "workload", Namespace: "default", Name: "api-v2"},
	}}
	alerts := []*store.Alert{
		{ID: "1", Status: "firing", Title: "deploy api", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"cluster": "env-dev02", "namespace": "default", "deployment": "api"}},
		{ID: "2", Status: "firing", Title: "deploy api-v2", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"cluster": "env-dev02", "namespace": "default", "deployment": "api-v2"}},
		{ID: "3", Status: "firing", Title: "other cluster", Severity: "warning", StartsAt: now,
			Labels: map[string]any{"cluster": "dev", "namespace": "default", "deployment": "api"}},
	}
	attachAlerts(snap, alerts, "dev02", nil)
	byID := map[string]SNode{}
	for _, n := range snap.Nodes {
		byID[n.ID] = n
	}
	if got := byID["k8s:deploy:default/api"]; got.AlertCount != 1 || got.Alerts[0].ID != "1" {
		t.Fatalf("api node should only see deploy=api: %+v", got.Alerts)
	}
	if got := byID["k8s:deploy:default/api-v2"]; got.AlertCount != 1 || got.Alerts[0].ID != "2" {
		t.Fatalf("api-v2 node should only see deploy=api-v2: %+v", got.Alerts)
	}
	if !clusterMatches("env-dev02", "dev02") || !clusterMatches("dev02", "env-dev02") {
		t.Fatalf("token suffix should still match")
	}
	if clusterMatches("dev", "dev02") || clusterMatches("dev", "dev01") {
		t.Fatalf("'dev' must not match dev01/dev02")
	}
}

// 被静默的告警不应该再关联到拓扑节点上：告警列表默认隐藏静默，拓扑上还挂红点
// 会让两个地方对同一条告警的呈现自相矛盾。
func TestAttachAlertsSkipsSuppressed(t *testing.T) {
	now := time.Now()
	snap := &Snapshot{Nodes: []SNode{
		{ID: "k8s:deploy:default/api", Kind: "k8s", Category: "workload", Namespace: "default", Name: "api"},
	}}
	firing := &store.Alert{ID: "1", Status: "firing", Title: "Pod CrashLoop", Severity: "warning", StartsAt: now,
		Labels: map[string]any{"namespace": "default", "pod": "api-abc"}}
	attachAlerts(snap, []*store.Alert{firing}, "", func(a *store.Alert) bool { return a.ID == "1" })
	if snap.Nodes[0].AlertCount != 0 || len(snap.Nodes[0].Alerts) != 0 {
		t.Fatalf("suppressed alert must not attach: %+v", snap.Nodes[0])
	}
}

// 坐标 key 形状校验与数量上限：任意字符串都能当 key 会让整份 JSONB 文档被撑大。
func TestNormalizeDocGuardsPositions(t *testing.T) {
	doc := &store.TopologyDoc{
		Nodes: []store.TopologyNode{{ID: "gw", Name: "Gateway"}},
		Positions: map[string]store.TopologyPos{
			"gw":                          {X: 1, Y: 2},
			"k8s:deploy:default/web":      {X: 3, Y: 4},
			"bad key with space and much": {X: 5, Y: 6},
			"":                            {X: 7, Y: 8},
		},
	}
	if err := NormalizeDoc(doc); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(doc.Positions) != 2 {
		t.Fatalf("invalid position keys should be dropped: %+v", doc.Positions)
	}
	if _, ok := doc.Positions["gw"]; !ok {
		t.Fatalf("manual position lost")
	}
	if _, ok := doc.Positions["k8s:deploy:default/web"]; !ok {
		t.Fatalf("k8s position lost")
	}

	many := make(map[string]store.TopologyPos, MaxPositions+1)
	for i := 0; i <= MaxPositions; i++ {
		many["k8s:svc:default/s-"+strconv.Itoa(i)] = store.TopologyPos{X: 1, Y: 1}
	}
	if err := NormalizeDoc(&store.TopologyDoc{Positions: many}); err == nil {
		t.Fatalf("positions over limit should be rejected")
	}
}
