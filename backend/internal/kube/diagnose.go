package kube

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type DiagIssue struct {
	Severity   string      `json:"severity"`
	Category   string      `json:"category"`
	Kind       string      `json:"kind"`
	Name       string      `json:"name"`
	Namespace  string      `json:"namespace,omitempty"`
	Resource   string      `json:"resource"`
	Message    string      `json:"message"`
	Suggestion string      `json:"suggestion"`
	Evidence   string      `json:"evidence"`
	Container  string      `json:"container,omitempty"`
	Node       string      `json:"node,omitempty"`
	Events     []diagEvent `json:"events,omitempty"`
	ObjectUID  types.UID   `json:"objectUID,omitempty"`
}

type diagEvent struct {
	Reason   string    `json:"reason"`
	Count    int32     `json:"count"`
	LastSeen time.Time `json:"lastSeen"`
	Source   string    `json:"source,omitempty"`
}

type diagCheck struct {
	Kind    string `json:"kind"`
	Scanned int    `json:"scanned"`
	Issues  int    `json:"issues"`
	Error   string `json:"error,omitempty"`
}

type diagScan struct {
	diagCheck
	run   func(context.Context) error
	items []DiagIssue
}

func (s *diagScan) add(meta metav1.Object, category, severity, message, evidence, suggestion string) *DiagIssue {
	ref := s.Kind + "/"
	if meta.GetNamespace() != "" {
		ref += meta.GetNamespace() + "/"
	}
	s.items = append(s.items, DiagIssue{Kind: s.Kind, Name: meta.GetName(), Namespace: meta.GetNamespace(), ObjectUID: meta.GetUID(),
		Resource: ref + meta.GetName(), Category: category, Severity: severity, Message: message, Evidence: evidence, Suggestion: suggestion})
	return &s.items[len(s.items)-1]
}

// Process one page at a time. Each check owns its accumulator until all workers return.
func scanPages[L metav1.ListInterface, T any](kind string, list func(context.Context, metav1.ListOptions) (L, error), items func(L) []T, inspect func(*diagScan, *T)) *diagScan {
	s := &diagScan{diagCheck: diagCheck{Kind: kind}}
	s.run = func(ctx context.Context) error {
		opts := metav1.ListOptions{Limit: 500}
		if kind == "Event" {
			opts.FieldSelector = "type=Warning"
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			page, err := list(ctx, opts)
			if err != nil {
				return err
			}
			rows := items(page)
			for i := range rows {
				inspect(s, &rows[i])
			}
			s.Scanned += len(rows)
			opts.Continue = page.GetContinue()
			if opts.Continue == "" {
				return nil
			}
		}
	}
	return s
}

func diagError(err error) string {
	switch {
	case apierrors.IsForbidden(err):
		return "缺少 list 权限"
	case apierrors.IsUnauthorized(err):
		return "集群认证失败"
	case errors.Is(err, context.DeadlineExceeded), apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return "读取超时"
	case apierrors.IsTooManyRequests(err):
		return "API Server 限流"
	case apierrors.IsNotFound(err):
		return "资源 API 不可用"
	case apierrors.IsResourceExpired(err):
		return "分页快照已过期"
	default:
		return "读取失败，请检查集群连接"
	}
}

var diagOrder = map[string]int{"critical": 0, "warning": 1, "info": 2}

// Diagnose only lists resources. A failed API must not mask other checks.
func Diagnose(ctx context.Context, c *Client) (map[string]any, error) {
	return DiagnoseNamespace(ctx, c, "")
}

// DiagnoseNamespace uses scoped list calls so a busy namespace cannot crowd
// other namespaces out of the bounded results.
func DiagnoseNamespace(ctx context.Context, c *Client, ns string) (map[string]any, error) {
	if ns != "" && len(validation.IsDNS1123Label(ns)) > 0 {
		return nil, fmt.Errorf("%w: 命名空间无效", ErrBadRequest)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	core, apps := c.Typed.CoreV1(), c.Typed.AppsV1()
	warnings := eventIndex{}
	events := scanPages("Event", core.Events(ns).List, func(l *corev1.EventList) []corev1.Event { return l.Items }, func(_ *diagScan, e *corev1.Event) {
		if ns == "" || e.InvolvedObject.Namespace == ns {
			warnings.record(e, start.Add(-time.Hour))
		}
	})
	scans := []*diagScan{
		events,
		scanPages("Pod", core.Pods(ns).List, func(l *corev1.PodList) []corev1.Pod { return l.Items }, func(s *diagScan, p *corev1.Pod) { inspectPod(s, p, start) }),
		scanPages("Deployment", apps.Deployments(ns).List, func(l *appsv1.DeploymentList) []appsv1.Deployment { return l.Items }, inspectDeployment),
		scanPages("StatefulSet", apps.StatefulSets(ns).List, func(l *appsv1.StatefulSetList) []appsv1.StatefulSet { return l.Items }, inspectStatefulSet),
		scanPages("DaemonSet", apps.DaemonSets(ns).List, func(l *appsv1.DaemonSetList) []appsv1.DaemonSet { return l.Items }, inspectDaemonSet),
		scanPages("Job", c.Typed.BatchV1().Jobs(ns).List, func(l *batchv1.JobList) []batchv1.Job { return l.Items }, inspectJob),
		scanPages("PVC", core.PersistentVolumeClaims(ns).List, func(l *corev1.PersistentVolumeClaimList) []corev1.PersistentVolumeClaim { return l.Items }, inspectClaim),
	}
	if ns == "" {
		scans = append(scans,
			scanPages("Node", core.Nodes().List, func(l *corev1.NodeList) []corev1.Node { return l.Items }, inspectNode),
			scanPages("PV", core.PersistentVolumes().List, func(l *corev1.PersistentVolumeList) []corev1.PersistentVolume { return l.Items }, inspectVolume),
		)
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, scan := range scans {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := scan.run(ctx); err != nil {
				scan.Error = diagError(err)
			}
		})
	}
	wg.Wait()
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, ctx.Err()
	}
	issues := make([]DiagIssue, 0, 32)
	skipped := []string{}
	checks := make([]diagCheck, 0, len(scans))
	for _, scan := range scans[1:] {
		issues = append(issues, scan.items...)
	}
	warnings.attach(issues, events)
	issues = append(issues, events.items...)
	for _, scan := range scans {
		if scan.Error != "" {
			skipped = append(skipped, scan.Kind)
		}
		scan.Issues = len(scan.items)
		checks = append(checks, scan.diagCheck)
	}
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.Severity != b.Severity {
			return diagOrder[a.Severity] < diagOrder[b.Severity]
		}
		if len(a.Events) > 0 && len(b.Events) > 0 && !a.Events[0].LastSeen.Equal(b.Events[0].LastSeen) {
			return a.Events[0].LastSeen.After(b.Events[0].LastSeen)
		}
		if (len(a.Events) > 0) != (len(b.Events) > 0) {
			return len(a.Events) > 0
		}
		if a.Resource != b.Resource {
			return a.Resource < b.Resource
		}
		if a.ObjectUID != b.ObjectUID {
			return a.ObjectUID < b.ObjectUID
		}
		return a.Message < b.Message
	})
	summary := map[string]int{"critical": 0, "warning": 0, "info": 0, "total": len(issues)}
	for _, it := range issues {
		summary[it.Severity]++
	}
	return map[string]any{"namespace": ns, "generatedAt": time.Now().UTC().Format(time.RFC3339), "durationMs": time.Since(start).Milliseconds(),
		"items": issues[:min(len(issues), 300)], "checks": checks, "recentWarnings": warnings.records, "skipped": skipped, "summary": summary}, nil
}

type eventRef struct {
	kind, ns, name string
	uid            types.UID
}

type eventIndex struct {
	records int
	groups  map[eventRef][]diagEvent
}

func (idx *eventIndex) record(e *corev1.Event, cutoff time.Time) {
	if e.Type != corev1.EventTypeWarning {
		return
	}
	last, count := eventObservation(e)
	if last.Before(cutoff) {
		return
	}
	idx.records++
	obj := e.InvolvedObject
	if obj.Kind == "" || obj.Name == "" {
		return
	}
	kind := obj.Kind
	switch kind {
	case "PersistentVolumeClaim":
		kind = "PVC"
	case "PersistentVolume":
		kind = "PV"
	}
	ref := eventRef{kind, obj.Namespace, obj.Name, obj.UID}
	if idx.groups == nil {
		idx.groups = make(map[eventRef][]diagEvent)
	}
	source := e.ReportingController
	if source == "" {
		source = e.Source.Component
	}
	ev := diagEvent{Reason: e.Reason, LastSeen: last, Count: count, Source: source}
	// Keep structured fields only. An event message can contain arbitrary application output.
	rows := append(idx.groups[ref], ev)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].LastSeen.After(rows[j].LastSeen) })
	idx.groups[ref] = rows[:min(3, len(rows))]
}

func (idx *eventIndex) attach(issues []DiagIssue, events *diagScan) {
	matched := map[eventRef]bool{}
	for i := range issues {
		it := &issues[i]
		ref := eventRef{it.Kind, it.Namespace, it.Name, it.ObjectUID}
		it.Events = idx.groups[ref]
		matched[ref] = true
	}
	for ref, rows := range idx.groups {
		if matched[ref] {
			continue
		}
		// An event alone is historical evidence, not proof of a current outage.
		resource := ref.kind + "/" + ref.name
		if ref.ns != "" {
			resource = ref.kind + "/" + ref.ns + "/" + ref.name
		}
		events.items = append(events.items, DiagIssue{Severity: "info", Category: "Event", Kind: ref.kind, Namespace: ref.ns, Name: ref.name,
			Resource: resource, ObjectUID: ref.uid, Events: rows, Message: "近期 Warning · " + rows[0].Reason,
			Evidence:   fmt.Sprintf("最近记录 %s · 累计 %d 次", rows[0].Reason, rows[0].Count),
			Suggestion: "到事件中心核对时间和来源，确认该对象是否已恢复或被替换。"})
	}
}

func suffixReason(r string) string {
	if strings.TrimSpace(r) == "" {
		return ""
	}
	return " · " + r
}
