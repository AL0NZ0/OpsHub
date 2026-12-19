package kube

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func ts(t metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func tsPtr(t *metav1.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func humanAge(t metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return time.Since(t.Time).Truncate(time.Second).String()
}

// ---------- Namespaces ----------

func ListNamespaces(ctx context.Context, c *Client) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for _, n := range list.Items {
		out = append(out, map[string]any{
			"name": n.Name, "status": string(n.Status.Phase), "labels": n.Labels, "createdAt": ts(n.CreationTimestamp), "age": humanAge(n.CreationTimestamp),
		})
	}
	return out, nil
}

// ---------- Nodes ----------

func nodeReady(n *corev1.Node) bool {
	for _, cond := range n.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

func nodeStatus(n *corev1.Node) string {
	if nodeReady(n) {
		if n.Spec.Unschedulable {
			return "SchedulingDisabled"
		}
		return "Ready"
	}
	return "NotReady"
}

func nodeRoles(n *corev1.Node) string {
	var roles []string
	for k := range n.Labels {
		if strings.HasPrefix(k, "node-role.kubernetes.io/") {
			if r := strings.TrimPrefix(k, "node-role.kubernetes.io/"); r != "" {
				roles = append(roles, r)
			}
		}
	}
	if len(roles) == 0 {
		return "worker"
	}
	sort.Strings(roles)
	return strings.Join(roles, ",")
}

func ListNodes(ctx context.Context, c *Client) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		n := &list.Items[i]
		ip := n.Status.Addresses
		internalIP := ""
		for _, a := range ip {
			if a.Type == corev1.NodeInternalIP {
				internalIP = a.Address
				break
			}
		}
		cpuCap := n.Status.Capacity.Cpu().MilliValue()
		memCap := n.Status.Capacity.Memory().Value()
		out = append(out, map[string]any{
			"uid": n.UID, "name": n.Name, "status": nodeStatus(n), "roles": nodeRoles(n), "version": n.Status.NodeInfo.KubeletVersion,
			"internalIP": internalIP, "schedulable": !n.Spec.Unschedulable, "os": n.Status.NodeInfo.OSImage,
			"architecture": n.Status.NodeInfo.Architecture, "containerRuntime": n.Status.NodeInfo.ContainerRuntimeVersion,
			"cpuCapacityMilli": cpuCap, "memCapacityBytes": memCap, "pods": n.Status.Capacity.Pods().Value(),
			"createdAt": ts(n.CreationTimestamp), "age": humanAge(n.CreationTimestamp),
			"labels": n.Labels,
		})
	}
	return out, nil
}

func GetNodeDetail(ctx context.Context, c *Client, name string) (map[string]any, error) {
	n, err := c.Typed.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var taints []map[string]any
	for _, t := range n.Spec.Taints {
		taints = append(taints, map[string]any{"key": t.Key, "value": t.Value, "effect": string(t.Effect)})
	}
	var conds []map[string]any
	for _, cond := range n.Status.Conditions {
		conds = append(conds, map[string]any{"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason, "message": cond.Message, "lastTransitionTime": ts(cond.LastTransitionTime)})
	}
	var addrs []map[string]any
	for _, a := range n.Status.Addresses {
		addrs = append(addrs, map[string]any{"type": string(a.Type), "address": a.Address})
	}
	cpuCap := n.Status.Capacity.Cpu().MilliValue()
	memCap := n.Status.Capacity.Memory().Value()
	return map[string]any{
		"name": n.Name, "status": nodeStatus(n), "roles": nodeRoles(n), "version": n.Status.NodeInfo.KubeletVersion,
		"os": n.Status.NodeInfo.OSImage, "kernelVersion": n.Status.NodeInfo.KernelVersion, "architecture": n.Status.NodeInfo.Architecture,
		"containerRuntime": n.Status.NodeInfo.ContainerRuntimeVersion, "kubeProxyVersion": n.Status.NodeInfo.KubeProxyVersion,
		"schedulable": !n.Spec.Unschedulable, "createdAt": ts(n.CreationTimestamp), "age": humanAge(n.CreationTimestamp),
		"labels": n.Labels, "annotations": n.Annotations, "taints": taints, "conditions": conds, "addresses": addrs,
		"cpuCapacityMilli": cpuCap, "memCapacityBytes": memCap,
		"cpuAllocatableMilli": n.Status.Allocatable.Cpu().MilliValue(), "memAllocatableBytes": n.Status.Allocatable.Memory().Value(),
		"podCapacity": n.Status.Capacity.Pods().Value(),
	}, nil
}

// ---------- Workloads ----------

func Deployments(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		d := &list.Items[i]
		out = append(out, deploymentRow(d))
	}
	return out, nil
}

func deploymentRow(d *appsv1.Deployment) map[string]any {
	var imgs []string
	cts := make([]map[string]any, 0, len(d.Spec.Template.Spec.Containers))
	for _, ct := range d.Spec.Template.Spec.Containers {
		imgs = append(imgs, ct.Image)
		cts = append(cts, map[string]any{"name": ct.Name, "image": ct.Image})
	}
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	return map[string]any{
		"namespace": d.Namespace, "name": d.Name, "ready": fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desired),
		"desired": desired, "available": d.Status.AvailableReplicas, "updated": d.Status.UpdatedReplicas,
		"images": imgs, "containers": cts, "labels": d.Labels, "createdAt": ts(d.CreationTimestamp), "age": humanAge(d.CreationTimestamp),
		"status": deployStatus(d, desired),
	}
}

func deployStatus(d *appsv1.Deployment, desired int32) string {
	if d.DeletionTimestamp != nil {
		return "Terminating"
	}
	if d.Status.ReadyReplicas >= desired && d.Status.UpdatedReplicas >= desired && d.Status.AvailableReplicas >= desired {
		return "Running"
	}
	if d.Status.UnavailableReplicas > 0 || d.Status.ReadyReplicas < desired {
		return "Updating"
	}
	return "Running"
}

func DeploymentDetail(ctx context.Context, c *Client, ns, name string) (map[string]any, error) {
	d, err := c.Typed.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var containers []map[string]any
	for _, ct := range d.Spec.Template.Spec.Containers {
		ports := []string{}
		for _, p := range ct.Ports {
			ports = append(ports, fmt.Sprintf("%d/%s", p.ContainerPort, p.Protocol))
		}
		containers = append(containers, map[string]any{
			"name": ct.Name, "image": ct.Image, "ports": ports,
			"cpuRequest": ct.Resources.Requests.Cpu().String(), "cpuLimit": ct.Resources.Limits.Cpu().String(),
			"memRequest": ct.Resources.Requests.Memory().String(), "memLimit": ct.Resources.Limits.Memory().String(),
		})
	}
	var conds []map[string]any
	for _, cond := range d.Status.Conditions {
		conds = append(conds, map[string]any{"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason, "message": cond.Message, "updateTime": ts(cond.LastUpdateTime)})
	}
	sel, _ := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	var pods []map[string]any
	if sel != nil {
		if pl, err := c.Typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: sel.String()}); err == nil {
			for i := range pl.Items {
				pods = append(pods, podRow(&pl.Items[i]))
			}
		}
	}
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	rev := ""
	if d.Annotations != nil {
		rev = d.Annotations["deployment.kubernetes.io/revision"]
	}
	return map[string]any{
		"namespace": d.Namespace, "name": d.Name, "ready": fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desired),
		"desired": desired, "status": deployStatus(d, desired), "revision": rev,
		"strategy": string(d.Spec.Strategy.Type), "selector": d.Spec.Selector, "labels": d.Labels, "annotations": d.Annotations,
		"paused": d.Spec.Paused, "containers": containers, "conditions": conds, "pods": pods,
		"createdAt": ts(d.CreationTimestamp), "age": humanAge(d.CreationTimestamp),
	}, nil
}

func StatefulSets(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		s := &list.Items[i]
		desired := int32(1)
		if s.Spec.Replicas != nil {
			desired = *s.Spec.Replicas
		}
		var imgs []string
		cts := make([]map[string]any, 0, len(s.Spec.Template.Spec.Containers))
		for _, ct := range s.Spec.Template.Spec.Containers {
			imgs = append(imgs, ct.Image)
			cts = append(cts, map[string]any{"name": ct.Name, "image": ct.Image})
		}
		out = append(out, map[string]any{
			"namespace": s.Namespace, "name": s.Name, "ready": fmt.Sprintf("%d/%d", s.Status.ReadyReplicas, desired),
			"desired": desired, "serviceName": s.Spec.ServiceName, "images": imgs, "containers": cts, "labels": s.Labels,
			"createdAt": ts(s.CreationTimestamp), "age": humanAge(s.CreationTimestamp),
		})
	}
	return out, nil
}

func DaemonSets(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.AppsV1().DaemonSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		d := &list.Items[i]
		var imgs []string
		cts := make([]map[string]any, 0, len(d.Spec.Template.Spec.Containers))
		for _, ct := range d.Spec.Template.Spec.Containers {
			imgs = append(imgs, ct.Image)
			cts = append(cts, map[string]any{"name": ct.Name, "image": ct.Image})
		}
		out = append(out, map[string]any{
			"namespace": d.Namespace, "name": d.Name, "ready": fmt.Sprintf("%d/%d", d.Status.NumberReady, d.Status.DesiredNumberScheduled),
			"desired": d.Status.DesiredNumberScheduled, "images": imgs, "containers": cts, "labels": d.Labels,
			"createdAt": ts(d.CreationTimestamp), "age": humanAge(d.CreationTimestamp),
		})
	}
	return out, nil
}

func Jobs(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		j := &list.Items[i]
		completions := int32(1)
		if j.Spec.Completions != nil {
			completions = *j.Spec.Completions
		}
		var imgs []string
		for _, ct := range j.Spec.Template.Spec.Containers {
			imgs = append(imgs, ct.Image)
		}
		status := "Running"
		for _, cond := range j.Status.Conditions {
			if cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue {
				status = "Complete"
			}
			if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
				status = "Failed"
			}
		}
		out = append(out, map[string]any{
			"namespace": j.Namespace, "name": j.Name, "ready": fmt.Sprintf("%d/%d", j.Status.Succeeded, completions),
			"completions": completions, "succeeded": j.Status.Succeeded, "failed": j.Status.Failed, "active": j.Status.Active,
			"status": status, "images": imgs, "labels": j.Labels, "createdAt": ts(j.CreationTimestamp), "age": humanAge(j.CreationTimestamp),
		})
	}
	return out, nil
}

func cronJobRow(ns, name, schedule string, suspend bool, active int, last metav1.Time, imgs []string, labels map[string]string, created metav1.Time) map[string]any {
	lastStr := ""
	if !last.IsZero() {
		lastStr = ts(last)
	}
	return map[string]any{
		"namespace": ns, "name": name, "schedule": schedule, "suspend": suspend,
		"active": active, "lastScheduleTime": lastStr, "images": imgs, "labels": labels,
		"createdAt": ts(created), "age": humanAge(created),
	}
}

// CronJobs 兼容老集群：batch/v1 不可用（K8s < 1.21）时回退 batch/v1beta1。
func CronJobs(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.BatchV1().CronJobs(ns).List(ctx, metav1.ListOptions{})
	if err == nil {
		out := make([]map[string]any, 0, len(list.Items))
		for i := range list.Items {
			cj := &list.Items[i]
			var imgs []string
			for _, ct := range cj.Spec.JobTemplate.Spec.Template.Spec.Containers {
				imgs = append(imgs, ct.Image)
			}
			var last metav1.Time
			if cj.Status.LastScheduleTime != nil {
				last = *cj.Status.LastScheduleTime
			}
			suspend := false
			if cj.Spec.Suspend != nil {
				suspend = *cj.Spec.Suspend
			}
			out = append(out, cronJobRow(cj.Namespace, cj.Name, cj.Spec.Schedule, suspend, len(cj.Status.Active), last, imgs, cj.Labels, cj.CreationTimestamp))
		}
		return out, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	beta, berr := c.Typed.BatchV1beta1().CronJobs(ns).List(ctx, metav1.ListOptions{})
	if berr != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(beta.Items))
	for i := range beta.Items {
		cj := &beta.Items[i]
		var imgs []string
		for _, ct := range cj.Spec.JobTemplate.Spec.Template.Spec.Containers {
			imgs = append(imgs, ct.Image)
		}
		var last metav1.Time
		if cj.Status.LastScheduleTime != nil {
			last = *cj.Status.LastScheduleTime
		}
		suspend := false
		if cj.Spec.Suspend != nil {
			suspend = *cj.Spec.Suspend
		}
		out = append(out, cronJobRow(cj.Namespace, cj.Name, cj.Spec.Schedule, suspend, len(cj.Status.Active), last, imgs, cj.Labels, cj.CreationTimestamp))
	}
	return out, nil
}

// ---------- Pods ----------

func podPhaseReason(p *corev1.Pod) (phase, reason string) {
	phase = string(p.Status.Phase)
	if p.Status.Reason != "" {
		reason = p.Status.Reason
	}
	if p.DeletionTimestamp != nil {
		return "Terminating", reason
	}
	for _, cs := range p.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" && cs.State.Waiting.Reason != "ContainerCreating" {
			reason = cs.State.Waiting.Reason
		}
		if cs.State.Terminated != nil && cs.State.Terminated.Reason != "" && p.Status.Phase == corev1.PodRunning {
			reason = cs.State.Terminated.Reason
		}
	}
	return
}

// podDisplayStatus 生成 kubectl get pods 风格的 STATUS：除 Pod 阶段外，优先展示容器真实的
// Waiting / Terminated 原因（ContainerCreating、PodInitializing、ImagePullBackOff、CrashLoopBackOff、Init:0/2 等），
// 避免刚调度、还在拉镜像/建容器的 Pod 一律显示为 Pending。
func podDisplayStatus(p *corev1.Pod) string {
	if p.DeletionTimestamp != nil {
		return "Terminating"
	}
	phase := string(p.Status.Phase)
	reason := phase
	if p.Status.Reason != "" {
		reason = p.Status.Reason
	}
	// 已终止阶段：与 kubectl 一致，Succeeded 显示 Completed、Failed 显示 Error；带 Status.Reason 时优先显示原因（如 Evicted / NodeLost）
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		if p.Status.Reason != "" {
			return p.Status.Reason
		}
		if p.Status.Phase == corev1.PodSucceeded {
			return "Completed"
		}
		return "Error"
	}
	// 初始化容器：取第一个未完成 init 容器的状态
	initCount := len(p.Spec.InitContainers)
	initStatuses := p.Status.InitContainerStatuses
	for i := range initStatuses {
		cs := initStatuses[i]
		if cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0 {
			continue
		}
		switch {
		case cs.State.Terminated != nil:
			t := cs.State.Terminated
			switch {
			case t.Reason != "":
				return "Init:" + t.Reason
			case t.Signal != 0:
				return fmt.Sprintf("Init:Signal:%d", t.Signal)
			default:
				return fmt.Sprintf("Init:ExitCode:%d", t.ExitCode)
			}
		case cs.State.Waiting != nil && cs.State.Waiting.Reason != "" && cs.State.Waiting.Reason != "PodInitializing":
			return "Init:" + cs.State.Waiting.Reason
		default:
			return fmt.Sprintf("Init:%d/%d", i, initCount)
		}
	}
	if initCount > len(initStatuses) {
		// init 容器还没拿到状态（已调度、准备初始化）
		return fmt.Sprintf("Init:%d/%d", len(initStatuses), initCount)
	}
	// 业务容器：与 kubectl 一致，倒序遍历，最终以第一个容器（索引 0）的原因为准
	for i := len(p.Status.ContainerStatuses) - 1; i >= 0; i-- {
		cs := p.Status.ContainerStatuses[i]
		switch {
		case cs.State.Terminated != nil && cs.State.Terminated.Reason == "":
			if cs.State.Terminated.Signal != 0 {
				reason = fmt.Sprintf("Signal:%d", cs.State.Terminated.Signal)
			} else {
				reason = fmt.Sprintf("ExitCode:%d", cs.State.Terminated.ExitCode)
			}
		case cs.State.Terminated != nil && cs.State.Terminated.Reason != "":
			reason = cs.State.Terminated.Reason
		case cs.State.Waiting != nil && cs.State.Waiting.Reason != "" && cs.State.Waiting.Reason != "PodInitializing":
			reason = cs.State.Waiting.Reason
		}
	}
	return reason
}

func podRow(p *corev1.Pod) map[string]any {
	ready := 0
	var restarts int32
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Ready {
			ready++
		}
		restarts += cs.RestartCount
	}
	total := len(p.Spec.Containers)
	var imgs []string
	var initImgs []string
	var cnames []string
	for _, ct := range p.Spec.InitContainers {
		initImgs = append(initImgs, ct.Image)
	}
	for _, ct := range p.Spec.Containers {
		imgs = append(imgs, ct.Image)
		cnames = append(cnames, ct.Name)
	}
	phase, reason := podPhaseReason(p)
	return map[string]any{
		"namespace": p.Namespace, "name": p.Name, "phase": phase, "reason": reason, "status": podDisplayStatus(p),
		"ready": fmt.Sprintf("%d/%d", ready, total), "restarts": restarts, "node": p.Spec.NodeName,
		"containerNames": cnames, "initImages": initImgs,
		"podIP": p.Status.PodIP, "hostIP": p.Status.HostIP, "images": imgs, "labels": p.Labels,
		"owner": podOwner(p), "createdAt": ts(p.CreationTimestamp), "age": humanAge(p.CreationTimestamp),
	}
}

func podOwner(p *corev1.Pod) string {
	if len(p.OwnerReferences) == 0 {
		return ""
	}
	return p.OwnerReferences[0].Kind + "/" + p.OwnerReferences[0].Name
}

func Pods(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, podRow(&list.Items[i]))
	}
	return out, nil
}

// containerEnvRows 返回容器环境变量：字面量直接给 value；valueFrom 只返回引用来源，不解析 Secret/ConfigMap 内容。
func containerEnvRows(ct corev1.Container) []map[string]any {
	out := make([]map[string]any, 0, len(ct.Env))
	for _, e := range ct.Env {
		row := map[string]any{"name": e.Name, "value": e.Value}
		if e.ValueFrom != nil {
			row["value"] = ""
			switch {
			case e.ValueFrom.SecretKeyRef != nil:
				row["source"] = "secretKeyRef"
				row["ref"] = e.ValueFrom.SecretKeyRef.Name + "/" + e.ValueFrom.SecretKeyRef.Key
			case e.ValueFrom.ConfigMapKeyRef != nil:
				row["source"] = "configMapKeyRef"
				row["ref"] = e.ValueFrom.ConfigMapKeyRef.Name + "/" + e.ValueFrom.ConfigMapKeyRef.Key
			case e.ValueFrom.FieldRef != nil:
				row["source"] = "fieldRef"
				row["ref"] = e.ValueFrom.FieldRef.FieldPath
			case e.ValueFrom.ResourceFieldRef != nil:
				row["source"] = "resourceFieldRef"
				row["ref"] = e.ValueFrom.ResourceFieldRef.Resource
			default:
				row["source"] = "valueFrom"
			}
		}
		out = append(out, row)
	}
	return out
}

func containerEnvFromRows(ct corev1.Container) []map[string]any {
	out := make([]map[string]any, 0, len(ct.EnvFrom))
	for _, ef := range ct.EnvFrom {
		row := map[string]any{"prefix": ef.Prefix, "source": "envFrom", "ref": ""}
		switch {
		case ef.SecretRef != nil:
			row["source"], row["ref"] = "secretRef", ef.SecretRef.Name
		case ef.ConfigMapRef != nil:
			row["source"], row["ref"] = "configMapRef", ef.ConfigMapRef.Name
		}
		out = append(out, row)
	}
	return out
}

func PodDetail(ctx context.Context, c *Client, ns, name string) (map[string]any, error) {
	p, err := c.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	// 容器镜像以 spec 为基准（Pending/未启动时 Status.Image 可能为空），状态里的镜像 ID 用于精确排查。
	specImages := make(map[string]string, len(p.Spec.Containers)+len(p.Spec.InitContainers))
	for _, ct := range p.Spec.InitContainers {
		specImages[ct.Name] = ct.Image
	}
	for _, ct := range p.Spec.Containers {
		specImages[ct.Name] = ct.Image
	}
	csRow := func(cs corev1.ContainerStatus) map[string]any {
		image := cs.Image
		if image == "" {
			image = specImages[cs.Name]
		}
		state := "unknown"
		detail := ""
		reason := ""
		message := ""
		exitCode := 0
		if cs.State.Running != nil {
			state = "running"
			detail = tsPtr(&cs.State.Running.StartedAt)
		} else if cs.State.Waiting != nil {
			state = "waiting"
			reason = cs.State.Waiting.Reason
			message = cs.State.Waiting.Message
			detail = cs.State.Waiting.Reason + ": " + cs.State.Waiting.Message
		} else if cs.State.Terminated != nil {
			state = "terminated"
			reason = cs.State.Terminated.Reason
			message = cs.State.Terminated.Message
			exitCode = int(cs.State.Terminated.ExitCode)
			detail = fmt.Sprintf("%s (exit %d)", cs.State.Terminated.Reason, cs.State.Terminated.ExitCode)
		}
		return map[string]any{
			"name": cs.Name, "image": image, "imageID": cs.ImageID, "ready": cs.Ready,
			"restartCount": cs.RestartCount, "state": state, "detail": detail,
			"reason": reason, "message": message, "exitCode": exitCode,
		}
	}
	var statuses, initStatuses []map[string]any
	for _, cs := range p.Status.ContainerStatuses {
		statuses = append(statuses, csRow(cs))
	}
	for _, cs := range p.Status.InitContainerStatuses {
		initStatuses = append(initStatuses, csRow(cs))
	}
	containerSpecRow := func(ct corev1.Container) map[string]any {
		var ports []string
		for _, port := range ct.Ports {
			ports = append(ports, fmt.Sprintf("%d/%s", port.ContainerPort, port.Protocol))
		}
		return map[string]any{
			"name": ct.Name, "image": ct.Image, "imagePullPolicy": string(ct.ImagePullPolicy), "ports": ports,
			"command": ct.Command, "args": ct.Args, "env": containerEnvRows(ct), "envFrom": containerEnvFromRows(ct),
			"cpuRequest": ct.Resources.Requests.Cpu().String(), "cpuLimit": ct.Resources.Limits.Cpu().String(),
			"memRequest": ct.Resources.Requests.Memory().String(), "memLimit": ct.Resources.Limits.Memory().String(),
			"volumeMounts": ct.VolumeMounts,
		}
	}
	var containers, initContainers []map[string]any
	allImages := make([]string, 0, len(p.Spec.Containers)+len(p.Spec.InitContainers))
	for _, ct := range p.Spec.InitContainers {
		initContainers = append(initContainers, containerSpecRow(ct))
		allImages = append(allImages, ct.Image)
	}
	for _, ct := range p.Spec.Containers {
		containers = append(containers, containerSpecRow(ct))
		allImages = append(allImages, ct.Image)
	}
	var conds []map[string]any
	for _, cond := range p.Status.Conditions {
		conds = append(conds, map[string]any{"type": string(cond.Type), "status": string(cond.Status), "reason": cond.Reason, "message": cond.Message})
	}
	var events []map[string]any
	podFields := fields.Set{"involvedObject.kind": "Pod", "involvedObject.name": name}
	if p.UID != "" {
		podFields["involvedObject.uid"] = string(p.UID)
	}
	if ev, err := c.Typed.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: podFields.AsSelector().String()}); err == nil {
		events = eventsToRows(ev.Items)
	}
	phase, reason := podPhaseReason(p)
	var vols []map[string]any
	for _, v := range p.Spec.Volumes {
		src := ""
		if v.ConfigMap != nil {
			src = "configMap:" + v.ConfigMap.Name
		} else if v.Secret != nil {
			src = "secret:" + v.Secret.SecretName
		} else if v.PersistentVolumeClaim != nil {
			src = "pvc:" + v.PersistentVolumeClaim.ClaimName
		} else if v.EmptyDir != nil {
			src = "emptyDir"
		} else if v.HostPath != nil {
			src = "hostPath:" + v.HostPath.Path
		} else if v.Projected != nil {
			src = "projected"
		}
		vols = append(vols, map[string]any{"name": v.Name, "source": src})
	}
	return map[string]any{
		"namespace": p.Namespace, "name": p.Name, "phase": phase, "reason": reason, "displayStatus": podDisplayStatus(p), "status": podRow(p)["ready"],
		"podIP": p.Status.PodIP, "hostIP": p.Status.HostIP, "node": p.Spec.NodeName, "qos": string(p.Status.QOSClass),
		"serviceAccount": p.Spec.ServiceAccountName, "priorityClass": p.Spec.PriorityClassName,
		"labels": p.Labels, "annotations": p.Annotations, "owner": podOwner(p),
		"images": allImages, "initContainers": initContainers,
		"containers": containers, "containerStatuses": statuses, "initContainerStatuses": initStatuses,
		"conditions": conds, "volumes": vols, "events": events,
		"createdAt": ts(p.CreationTimestamp), "age": humanAge(p.CreationTimestamp),
	}, nil
}

// ---------- Network ----------

func Services(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		s := &list.Items[i]
		var ports []string
		for _, p := range s.Spec.Ports {
			suffix := ""
			if p.NodePort != 0 {
				suffix = fmt.Sprintf(":%d", p.NodePort)
			}
			ports = append(ports, fmt.Sprintf("%d%s/%s", p.Port, suffix, p.Protocol))
		}
		var ext []string
		for _, ing := range s.Status.LoadBalancer.Ingress {
			if ing.IP != "" {
				ext = append(ext, ing.IP)
			} else if ing.Hostname != "" {
				ext = append(ext, ing.Hostname)
			}
		}
		if len(s.Spec.ExternalIPs) > 0 {
			ext = append(ext, s.Spec.ExternalIPs...)
		}
		out = append(out, map[string]any{
			"namespace": s.Namespace, "name": s.Name, "type": string(s.Spec.Type), "clusterIP": s.Spec.ClusterIP,
			"externalIP": strings.Join(ext, ","), "ports": strings.Join(ports, ", "), "selector": s.Spec.Selector,
			"labels": s.Labels, "createdAt": ts(s.CreationTimestamp), "age": humanAge(s.CreationTimestamp),
		})
	}
	return out, nil
}

func Ingresses(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		ing := &list.Items[i]
		cls := ""
		if ing.Spec.IngressClassName != nil {
			cls = *ing.Spec.IngressClassName
		}
		var hosts []string
		for _, r := range ing.Spec.Rules {
			if r.Host != "" {
				hosts = append(hosts, r.Host)
			}
		}
		var addrs []string
		for _, lb := range ing.Status.LoadBalancer.Ingress {
			if lb.IP != "" {
				addrs = append(addrs, lb.IP)
			} else if lb.Hostname != "" {
				addrs = append(addrs, lb.Hostname)
			}
		}
		out = append(out, map[string]any{
			"namespace": ing.Namespace, "name": ing.Name, "class": cls, "hosts": strings.Join(hosts, ", "),
			"address": strings.Join(addrs, ","), "rules": len(ing.Spec.Rules), "tls": len(ing.Spec.TLS) > 0,
			"labels": ing.Labels, "createdAt": ts(ing.CreationTimestamp), "age": humanAge(ing.CreationTimestamp),
		})
	}
	return out, nil
}

// ---------- Config ----------

func ConfigMaps(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().ConfigMaps(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for _, cm := range list.Items {
		entries := configMapEntries(&cm)
		keys := make([]string, 0, len(entries))
		for _, e := range entries {
			keys = append(keys, e.Key)
		}
		out = append(out, map[string]any{
			"namespace": cm.Namespace, "name": cm.Name, "dataCount": len(entries),
			"keys": keys, "dataPreview": buildDataPreview(entries), "immutable": cm.Immutable != nil && *cm.Immutable,
			"createdAt": ts(cm.CreationTimestamp), "age": humanAge(cm.CreationTimestamp),
		})
	}
	return out, nil
}

// Secrets 返回 Secret 列表摘要，仅包含元信息与 key 名。
// 安全约束：这里绝不返回（也不解码）任何 Secret 值；查看明文只能走 GetResourceData 详情接口。
func Secrets(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		s := &list.Items[i]
		keys := make([]string, 0, len(s.Data))
		for k := range s.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out = append(out, map[string]any{
			"namespace": s.Namespace, "name": s.Name, "type": string(s.Type), "dataCount": len(keys),
			"keys": keys, "createdAt": ts(s.CreationTimestamp), "age": humanAge(s.CreationTimestamp),
		})
	}
	return out, nil
}

// ---------- Storage ----------

func PVCs(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().PersistentVolumeClaims(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for _, p := range list.Items {
		sc := ""
		if p.Spec.StorageClassName != nil {
			sc = *p.Spec.StorageClassName
		}
		var modes []string
		for _, m := range p.Spec.AccessModes {
			modes = append(modes, string(m))
		}
		out = append(out, map[string]any{
			"namespace": p.Namespace, "name": p.Name, "status": string(p.Status.Phase),
			"capacity": p.Status.Capacity.Storage().String(), "accessModes": strings.Join(modes, ","),
			"storageClass": sc, "volumeName": p.Spec.VolumeName, "createdAt": ts(p.CreationTimestamp), "age": humanAge(p.CreationTimestamp),
		})
	}
	return out, nil
}

func StorageClasses(ctx context.Context, c *Client) ([]map[string]any, error) {
	list, err := c.Typed.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for _, sc := range list.Items {
		def := ""
		if sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" {
			def = "是"
		}
		reclaim := ""
		if sc.ReclaimPolicy != nil {
			reclaim = string(*sc.ReclaimPolicy)
		}
		expand := ""
		if sc.AllowVolumeExpansion != nil {
			expand = fmt.Sprintf("%v", *sc.AllowVolumeExpansion)
		}
		out = append(out, map[string]any{
			"name": sc.Name, "provisioner": sc.Provisioner, "reclaimPolicy": reclaim, "volumeBindingMode": stringPtrVal(sc.VolumeBindingMode),
			"allowVolumeExpansion": expand, "default": def, "createdAt": ts(sc.CreationTimestamp), "age": humanAge(sc.CreationTimestamp),
		})
	}
	return out, nil
}

func stringPtrVal(s *storagev1.VolumeBindingMode) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

// ---------- Events ----------

// Both the event center and diagnosis need the latest observation, even when
// the legacy timestamp predates a newer event series.
func eventObservation(e *corev1.Event) (time.Time, int32) {
	last := e.LastTimestamp.Time
	if e.EventTime.After(last) {
		last = e.EventTime.Time
	}
	count := max(e.Count, 1)
	if e.Series != nil {
		if e.Series.LastObservedTime.After(last) {
			last = e.Series.LastObservedTime.Time
		}
		count = max(count, e.Series.Count)
	}
	if last.IsZero() {
		last = e.CreationTimestamp.Time
	}
	return last.UTC(), count
}

func eventsToRows(items []corev1.Event) []map[string]any {
	type observed struct {
		event *corev1.Event
		last  time.Time
		count int32
	}
	rows := make([]observed, len(items))
	for i := range items {
		last, count := eventObservation(&items[i])
		rows[i] = observed{&items[i], last, count}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].last.After(rows[j].last) })
	rows = rows[:min(len(rows), 500)]
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		e := row.event
		source := e.Source.Component
		if source == "" {
			source = e.ReportingController
		}
		source = strings.TrimSpace(source + " " + e.Source.Host)
		lastSeen := ""
		if !row.last.IsZero() {
			lastSeen = row.last.Format(time.RFC3339Nano)
		}
		out = append(out, map[string]any{
			"type": e.Type, "reason": e.Reason, "message": e.Message, "namespace": e.Namespace,
			"objectKind": e.InvolvedObject.Kind, "objectName": e.InvolvedObject.Name, "objectUID": string(e.InvolvedObject.UID),
			"count": row.count, "firstSeen": ts(e.FirstTimestamp), "lastSeen": lastSeen, "source": source,
		})
	}
	return out
}

func Events(ctx context.Context, c *Client, ns, typ string) ([]map[string]any, error) {
	return EventsForObject(ctx, c, ns, typ, "")
}

func EventsForObject(ctx context.Context, c *Client, ns, typ, objectUID string) ([]map[string]any, error) {
	var selectors []fields.Selector
	if typ == corev1.EventTypeWarning || typ == corev1.EventTypeNormal {
		selectors = append(selectors, fields.OneTermEqualSelector("type", typ))
	}
	if objectUID != "" {
		selectors = append(selectors, fields.OneTermEqualSelector("involvedObject.uid", objectUID))
	}
	opts := metav1.ListOptions{FieldSelector: fields.AndSelectors(selectors...).String()}
	list, err := c.Typed.CoreV1().Events(ns).List(ctx, opts)
	if err != nil {
		return nil, err
	}
	return eventsToRows(list.Items), nil
}

// 让编译器保留 intstr 引用（端口格式化可能扩展使用）
var _ = intstr.FromInt(0)
