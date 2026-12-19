package kube

import (
	"context"
	"errors"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PodMetric 是 Pod 实时资源使用（依赖集群装 metrics-server）。
type PodMetric struct {
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	CPUMilli   int64             `json:"cpuMilli"`
	MemBytes   int64             `json:"memBytes"`
	Containers []ContainerMetric `json:"containers"`
}

var errNoMetrics = errors.New("集群未安装 metrics-server，无法获取实时资源数据")

type ContainerMetric struct {
	Name     string `json:"name"`
	CPUMilli int64  `json:"cpuMilli"`
	MemBytes int64  `json:"memBytes"`
}

func PodMetrics(ctx context.Context, c *Client, ns string) ([]PodMetric, error) {
	if c.Metrics == nil {
		return []PodMetric{}, errNoMetrics
	}
	list, err := c.Metrics.MetricsV1beta1().PodMetricses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]PodMetric, 0, len(list.Items))
	for _, pm := range list.Items {
		row := PodMetric{Namespace: pm.Namespace, Name: pm.Name, Containers: []ContainerMetric{}}
		for _, ct := range pm.Containers {
			cm := ContainerMetric{
				Name:     ct.Name,
				CPUMilli: ct.Usage.Cpu().MilliValue(),
				MemBytes: ct.Usage.Memory().Value(),
			}
			row.CPUMilli += cm.CPUMilli
			row.MemBytes += cm.MemBytes
			row.Containers = append(row.Containers, cm)
		}
		out = append(out, row)
	}
	return out, nil
}

type NodeMetric struct {
	Name      string `json:"name"`
	CPUMilli  int64  `json:"cpuMilli"`
	MemBytes  int64  `json:"memBytes"`
	Timestamp string `json:"timestamp"`
}

func NodeMetrics(ctx context.Context, c *Client) ([]NodeMetric, error) {
	if c.Metrics == nil {
		return []NodeMetric{}, errNoMetrics
	}
	list, err := c.Metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]NodeMetric, 0, len(list.Items))
	for _, nm := range list.Items {
		out = append(out, NodeMetric{
			Name:      nm.Name,
			CPUMilli:  nm.Usage.Cpu().MilliValue(),
			MemBytes:  nm.Usage.Memory().Value(),
			Timestamp: nm.Timestamp.UTC().Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	return out, nil
}

// WithMetrics 按需拉取指标，未指定 scope 时兼容原有聚合请求。
func WithMetrics(ctx context.Context, c *Client, ns, scope string) (map[string]any, error) {
	var (
		wg              sync.WaitGroup
		pods            []PodMetric
		nodes           []NodeMetric
		podErr, nodeErr error
	)
	if scope != "nodes" {
		wg.Go(func() { pods, podErr = PodMetrics(ctx, c, ns) })
	}
	if scope != "pods" {
		wg.Go(func() { nodes, nodeErr = NodeMetrics(ctx, c) })
	}
	wg.Wait()
	msg := ""
	if podErr != nil {
		msg = podErr.Error()
	} else if nodeErr != nil {
		msg = nodeErr.Error()
	}
	return map[string]any{
		"pods": pods, "nodes": nodes, "available": podErr == nil && nodeErr == nil, "message": msg,
	}, nil
}
