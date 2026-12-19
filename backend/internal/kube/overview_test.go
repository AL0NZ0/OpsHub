package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

func TestPodRequests(t *testing.T) {
	requests := func(cpu, memory string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}
	}
	container := func(cpu, memory string) corev1.Container {
		return corev1.Container{Resources: corev1.ResourceRequirements{Requests: requests(cpu, memory)}}
	}
	always := corev1.ContainerRestartPolicyAlways
	sidecar := container("100m", "20Mi")
	sidecar.RestartPolicy = &always
	pod := corev1.Pod{Spec: corev1.PodSpec{
		NodeName:       "node-a",
		InitContainers: []corev1.Container{sidecar, container("1", "40Mi")},
		Containers:     []corev1.Container{container("500m", "100Mi"), container("200m", "20Mi")},
		Overhead:       requests("10m", "1Mi"),
	}}
	if got := podRequests(&pod); got != (resources{1110, 141 << 20}) {
		t.Fatalf("peak by resource: %+v", got)
	}
	for _, phase := range []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed, corev1.PodPending} {
		pod.Status.Phase = phase
		if phase == corev1.PodPending {
			pod.Spec.NodeName = ""
		}
		if got := podRequests(&pod); got != (resources{}) {
			t.Errorf("phase %s: %+v", phase, got)
		}
	}
}

func TestCountResources(t *testing.T) {
	for _, remaining := range []bool{true, false} {
		calls := 0
		n, err := countResources(t.Context(), func(_ context.Context, o metav1.ListOptions) (*corev1.ServiceList, error) {
			calls++
			if calls > 2 {
				return nil, errors.New("loop")
			}
			if o.Continue == "next" {
				return &corev1.ServiceList{Items: make([]corev1.Service, 3)}, nil
			}
			if o.Limit != 1 {
				t.Errorf("unexpected first limit %d", o.Limit)
			}
			meta := metav1.ListMeta{Continue: "next"}
			if remaining {
				n := int64(3)
				meta.RemainingItemCount = &n
			}
			return &corev1.ServiceList{ListMeta: meta, Items: make([]corev1.Service, 1)}, nil
		})
		if n != 4 || err != nil || (remaining && calls != 1) {
			t.Fatalf("count=%d calls=%d err=%v", n, calls, err)
		}
	}
}

type kubeTransport func(*http.Request) (*http.Response, error)

func (f kubeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mockCluster(t *testing.T, f kubeTransport) *Client {
	t.Helper()
	client, err := newClient(&rest.Config{Host: "https://cluster.test", Transport: f})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestVersionCancellation(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := c.serverVersion(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestMetricsScopeAndOverview(t *testing.T) {
	var pods, nodes atomic.Int32
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		body := `{"items":[]}`
		switch r.URL.Path {
		case "/version":
			body = `{"gitVersion":"v1.30.0"}`
		case "/api/v1/nodes":
			body = `{"items":[{"status":{"capacity":{"cpu":"4"},"allocatable":{"cpu":"3500m"}}}]}`
		case "/api/v1/pods":
			body = `{"items":[{"status":{"phase":"Unknown"}},{"status":{"phase":"Succeeded"}}]}`
		case "/apis/metrics.k8s.io/v1beta1/pods":
			pods.Add(1)
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			nodes.Add(1)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, tc := range []struct {
		scope       string
		pods, nodes int32
	}{{"nodes", 0, 1}, {"pods", 1, 1}, {"", 2, 2}} {
		data, err := WithMetrics(t.Context(), c, "", tc.scope)
		if err != nil || data["available"] != true || pods.Load() != tc.pods || nodes.Load() != tc.nodes {
			t.Fatalf("%s: %+v, %v", tc.scope, data, err)
		}
	}
	data, err := Overview(t.Context(), c)
	if err != nil || data["version"] != "v1.30.0" || data["cpuCapacityMilli"] != int64(4000) || data["cpuAllocatableMilli"] != int64(3500) || data["podUnknown"] != 1 || data["podSucceeded"] != 1 {
		t.Fatalf("overview: %+v, %v", data, err)
	}
}

func TestDiagnosisIncompleteAndTruncated(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		body := `{"items":[]}`
		switch r.URL.Path {
		case "/api/v1/nodes":
			body = `{"items":[` + strings.Repeat(`{},`, 300) + `{}]}`
		case "/api/v1/pods":
			return nil, errors.New("pods unavailable")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	res, err := Diagnose(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	summary := res["summary"].(map[string]int)
	if summary["critical"] != 301 || summary["total"] != 301 || len(res["items"].([]DiagIssue)) != 300 {
		t.Fatal(summary)
	}
	if skipped := res["skipped"].([]string); len(skipped) != 1 || skipped[0] != "Pod" {
		t.Fatal(skipped)
	}
}
