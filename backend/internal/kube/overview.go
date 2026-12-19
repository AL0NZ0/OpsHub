package kube

import (
	"context"
	"encoding/json"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
)

// Discovery.ServerVersion 不接受调用方的 context，改用同一客户端发起可取消的请求。
func (c *Client) serverVersion(ctx context.Context) (string, error) {
	raw, err := c.Typed.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return "", err
	}
	var v version.Info
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	return v.GitVersion, nil
}

// 只需要计数时先请求一项。旧版 API 未提供剩余数时，沿 continue 分页计数。
func countResources[T interface {
	runtime.Object
	metav1.ListInterface
}](ctx context.Context, list func(context.Context, metav1.ListOptions) (T, error)) (int, error) {
	opts := metav1.ListOptions{Limit: 1}
	total := 0
	for {
		result, err := list(ctx, opts)
		if err != nil {
			return 0, err
		}
		total += meta.LenList(result)
		if remaining := result.GetRemainingItemCount(); remaining != nil {
			return total + int(*remaining), nil
		}
		if result.GetContinue() == "" {
			return total, nil
		}
		opts = metav1.ListOptions{Limit: 500, Continue: result.GetContinue()}
	}
}

type resources struct{ cpu, memory int64 }

func quantities(r corev1.ResourceList) resources {
	return resources{r.Cpu().MilliValue(), r.Memory().Value()}
}

func (r resources) plus(b resources) resources {
	return resources{r.cpu + b.cpu, r.memory + b.memory}
}

// 常驻 init 容器会与后续 init 和应用容器并行。CPU 和内存分别取各阶段峰值。
func podRequests(p *corev1.Pod) resources {
	if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return resources{}
	}
	var running, peak resources
	for i := range p.Spec.InitContainers {
		ct := &p.Spec.InitContainers[i]
		stage := running.plus(quantities(ct.Resources.Requests))
		if ct.RestartPolicy != nil && *ct.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			running = stage
		}
		peak = resources{max(peak.cpu, stage.cpu), max(peak.memory, stage.memory)}
	}
	for i := range p.Spec.Containers {
		running = running.plus(quantities(p.Spec.Containers[i].Resources.Requests))
	}
	return resources{max(peak.cpu, running.cpu), max(peak.memory, running.memory)}.plus(quantities(p.Spec.Overhead))
}

func Overview(parent context.Context, c *Client) (map[string]any, error) {
	deadline, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	g, ctx := errgroup.WithContext(deadline)
	var (
		serverVersion                     string
		nodes                             *corev1.NodeList
		pods                              *corev1.PodList
		namespaces, deployments, services int
		hasMetrics                        bool
	)
	g.Go(func() error {
		var err error
		serverVersion, err = c.serverVersion(ctx)
		return err
	})
	g.Go(func() error {
		var err error
		nodes, err = c.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		return err
	})
	g.Go(func() error {
		var err error
		pods, err = c.Typed.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
		return err
	})
	g.Go(func() error {
		var err error
		namespaces, err = countResources(ctx, c.Typed.CoreV1().Namespaces().List)
		return err
	})
	g.Go(func() error {
		var err error
		deployments, err = countResources(ctx, c.Typed.AppsV1().Deployments("").List)
		return err
	})
	g.Go(func() error {
		var err error
		services, err = countResources(ctx, c.Typed.CoreV1().Services("").List)
		return err
	})
	if c.Metrics != nil {
		g.Go(func() error {
			probe, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			_, err := c.Metrics.MetricsV1beta1().PodMetricses("").List(probe, metav1.ListOptions{Limit: 1})
			hasMetrics = err == nil
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	ready := 0
	var capacity, allocatable, requests resources
	for i := range nodes.Items {
		n := &nodes.Items[i]
		if nodeReady(n) {
			ready++
		}
		capacity = capacity.plus(quantities(n.Status.Capacity))
		allocatable = allocatable.plus(quantities(n.Status.Allocatable))
	}
	phases := map[corev1.PodPhase]int{}
	for i := range pods.Items {
		p := &pods.Items[i]
		phases[p.Status.Phase]++
		requests = requests.plus(podRequests(p))
	}
	unknown := len(pods.Items) - phases[corev1.PodRunning] - phases[corev1.PodPending] - phases[corev1.PodSucceeded] - phases[corev1.PodFailed]
	return map[string]any{
		"version": serverVersion, "server": c.Config.Host,
		"nodeTotal": len(nodes.Items), "nodeReady": ready,
		"podTotal": len(pods.Items), "podRunning": phases[corev1.PodRunning],
		"podPending": phases[corev1.PodPending], "podFailed": phases[corev1.PodFailed],
		"podSucceeded": phases[corev1.PodSucceeded], "podUnknown": unknown,
		"namespaceCount": namespaces, "deploymentCount": deployments, "serviceCount": services,
		"cpuCapacityMilli": capacity.cpu, "memCapacityBytes": capacity.memory,
		"cpuAllocatableMilli": allocatable.cpu, "memAllocatableBytes": allocatable.memory,
		"cpuRequestMilli": requests.cpu, "memRequestBytes": requests.memory,
		"hasMetrics": hasMetrics,
	}, nil
}
