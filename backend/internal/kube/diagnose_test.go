package kube

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func mockKubeJSON(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDiagnosisPodThresholds(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	pending := func(d time.Duration) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: ago(d)}, Status: corev1.PodStatus{Phase: corev1.PodPending}}
	}
	unready := func(d time.Duration) corev1.Pod {
		return corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{
			{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: ago(d)},
		}}}
	}
	deleting := func(d time.Duration) corev1.Pod {
		p, ts := pending(time.Hour), ago(d)
		p.DeletionTimestamp = &ts
		return p
	}
	restarts := func(n int32) corev1.Pod {
		return corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning,
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "setup", RestartCount: 1}},
			ContainerStatuses:     []corev1.ContainerStatus{{Name: "app", RestartCount: n - 1}},
		}}
	}
	oom := func(d time.Duration) corev1.Pod {
		p := restarts(2)
		p.Status.ContainerStatuses[0].LastTerminationState.Terminated = &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137, FinishedAt: ago(d)}
		return p
	}
	blocked := pending(time.Second)
	blocked.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable}}
	initErr := pending(time.Hour)
	initErr.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "setup", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}}}}

	for _, tc := range []struct {
		name                       string
		pod                        corev1.Pod
		level, evidence, container string
	}{
		{"starting", pending(5*time.Minute - time.Second), "", "", ""},
		{"pending", pending(5 * time.Minute), "warning", "phase=Pending", ""},
		{"unschedulable", blocked, "warning", "Unschedulable", ""},
		{"transient readiness failure", unready(5*time.Minute - time.Second), "", "", ""},
		{"persistent readiness failure", unready(5 * time.Minute), "warning", "Ready=False", ""},
		{"deletion in progress", deleting(10 * time.Minute), "", "", ""},
		{"stuck deletion", deleting(10*time.Minute + time.Second), "warning", "删除", ""},
		{"few restarts", restarts(4), "", "", ""},
		{"cumulative restarts", restarts(5), "info", "restartCount", ""},
		{"init failure supersedes pending", initErr, "warning", "ErrImagePull", "setup"},
		{"recent OOM", oom(time.Hour - time.Second), "warning", "OOMKilled", "app"},
		{"OOM at cutoff", oom(time.Hour), "warning", "OOMKilled", "app"},
		{"old OOM", oom(time.Hour + time.Second), "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &diagScan{diagCheck: diagCheck{Kind: "Pod"}}
			inspectPod(s, &tc.pod, now)
			if tc.level == "" {
				if len(s.items) != 0 {
					t.Errorf("unexpected findings: %+v", s.items)
				}
				return
			}
			if len(s.items) != 1 {
				t.Fatalf("expected one finding, got %+v", s.items)
			}
			it := s.items[0]
			if it.Severity != tc.level || it.Container != tc.container || !strings.Contains(it.Message+it.Evidence, tc.evidence) {
				t.Errorf("want %q %q on %q, got %+v", tc.level, tc.evidence, tc.container, it)
			}
		})
	}
}

func TestDiagnosisNamespace(t *testing.T) {
	var mu sync.Mutex
	want := map[string]bool{
		"/api/v1/namespaces/ops/events":                 true,
		"/api/v1/namespaces/ops/pods":                   true,
		"/api/v1/namespaces/ops/persistentvolumeclaims": true,
		"/apis/apps/v1/namespaces/ops/deployments":      true,
		"/apis/apps/v1/namespaces/ops/statefulsets":     true,
		"/apis/apps/v1/namespaces/ops/daemonsets":       true,
		"/apis/batch/v1/namespaces/ops/jobs":            true,
	}
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if !want[r.URL.Path] {
			t.Errorf("unexpected request: %s", r.URL)
		}
		delete(want, r.URL.Path)
		if r.URL.Path == "/api/v1/namespaces/ops/events" {
			return mockKubeJSON(200, fmt.Sprintf(`{"items":[{"type":"Warning","reason":"FailedMount","involvedObject":{"kind":"Pod","namespace":"other","name":"worker"},"lastTimestamp":%q}]}`, time.Now().UTC().Format(time.RFC3339))), nil
		}
		return mockKubeJSON(200, `{"items":[]}`), nil
	})
	res, err := DiagnoseNamespace(t.Context(), c, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 0 || len(res["checks"].([]diagCheck)) != 7 {
		t.Fatalf("missing requests: %v, checks: %v", want, res["checks"])
	}
	if res["recentWarnings"] != 0 || len(res["items"].([]DiagIssue)) != 0 {
		t.Errorf("event from another namespace returned: %+v", res)
	}
	if _, err := DiagnoseNamespace(t.Context(), c, "../other"); !errors.Is(err, ErrBadRequest) {
		t.Errorf("invalid namespace should be rejected, got %v", err)
	}
}

func TestDiagnosisExpiredPagePreservesFindings(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/nodes" {
			return mockKubeJSON(200, `{"items":[]}`), nil
		}
		if r.URL.Query().Get("continue") != "" {
			return mockKubeJSON(410, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Expired","code":410}`), nil
		}
		return mockKubeJSON(200, `{"metadata":{"continue":"stale"},"items":[{"metadata":{"name":"node-b"},"status":{"conditions":[
      {"type":"Ready","status":"Unknown","reason":"NodeStatusUnknown"},
      {"type":"DiskPressure","status":"True"}
    ]}}]}`), nil
	})
	res, err := Diagnose(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	issues := res["items"].([]DiagIssue)
	if len(issues) != 2 || issues[0].Severity != "critical" || !strings.Contains(issues[0].Evidence, "NodeStatusUnknown") || !strings.Contains(issues[1].Evidence, "DiskPressure") {
		t.Fatalf("first page should survive in severity order: %+v", issues)
	}
	for _, check := range res["checks"].([]diagCheck) {
		if check.Kind == "Node" {
			if check.Scanned != 1 || check.Issues != 2 || !strings.Contains(check.Error, "过期") {
				t.Errorf("partial node scan: %+v", check)
			}
			return
		}
	}
	t.Error("missing node check")
}

func TestDiagnosisPagedPodsAndForbiddenNodes(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || q.Get("limit") != "500" {
			t.Errorf("expected paged GET, got %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/api/v1/nodes":
			return mockKubeJSON(403, `{"apiVersion":"v1","kind":"Status","status":"Failure","message":"private error details","reason":"Forbidden","code":403}`), nil
		case "/api/v1/pods":
			switch q.Get("continue") {
			case "":
				return mockKubeJSON(200, `{"metadata":{"continue":"page-2"},"items":[
       {"metadata":{"name":"done","namespace":"ops"},"status":{"phase":"Succeeded","containerStatuses":[{"name":"main","restartCount":12}]}}
     ]}`), nil
			case "page-2":
				return mockKubeJSON(200, fmt.Sprintf(`{"items":[{
       "metadata":{"name":"worker","namespace":"ops","uid":"current"},
       "spec":{"nodeName":"node-a","containers":[{"name":"main"}]},
       "status":{"phase":"Running","containerStatuses":[{
         "name":"main","restartCount":8,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
         "lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":%q}}
       }]}
     }]}`, now.Format(time.RFC3339))), nil
			default:
				t.Errorf("bad continuation: %v", q)
			}
		}
		return mockKubeJSON(200, `{"items":[]}`), nil
	})
	res, err := Diagnose(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if skip := res["skipped"].([]string); len(skip) != 1 || skip[0] != "Node" {
		t.Fatalf("skipped = %v", skip)
	}
	checks := map[string]diagCheck{}
	for _, check := range res["checks"].([]diagCheck) {
		checks[check.Kind] = check
	}
	if got := checks["Node"]; !strings.Contains(got.Error, "权限") || strings.Contains(got.Error, "private") {
		t.Errorf("node error not classified: %+v", got)
	}
	if got := checks["Pod"]; got.Scanned != 2 || got.Issues != 1 || got.Error != "" {
		t.Errorf("pod scan: %+v", got)
	}
	issues := res["items"].([]DiagIssue)
	if len(issues) != 1 {
		t.Fatalf("expected only the crashing pod, got %+v", issues)
	}
	it := issues[0]
	if it.Resource != "Pod/ops/worker" || it.Severity != "critical" || it.Container != "main" || it.Node != "node-a" || !strings.Contains(it.Message+it.Evidence, "CrashLoopBackOff") || !strings.Contains(it.Evidence, "OOMKilled") {
		t.Fatalf("pod diagnosis missing evidence: %+v", it)
	}
}

func TestDiagnosisWarningHistory(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	recent := now.Add(-time.Minute)
	old := now.Add(-2 * time.Hour).Format(time.RFC3339)
	events := fmt.Sprintf(`{"items":[
  {"type":"Warning","reason":"BackOff","involvedObject":{"kind":"Pod","namespace":"ops","name":"worker","uid":"current"},"lastTimestamp":%q,"count":1,"series":{"lastObservedTime":%q,"count":14},"reportingComponent":"kubelet","message":"private event details"},
  {"type":"Warning","reason":"FailedMount","involvedObject":{"kind":"Pod","namespace":"ops","name":"worker","uid":"deleted"},"lastTimestamp":%q,"count":2},
  {"type":"Warning","reason":"TooOld","involvedObject":{"kind":"Pod","namespace":"ops","name":"worker","uid":"current"},"lastTimestamp":%q},
  {"type":"Normal","reason":"Pulled","involvedObject":{"kind":"Pod","namespace":"ops","name":"worker","uid":"current"},"lastTimestamp":%q}
 ]}`, old, recent.Format("2006-01-02T15:04:05.000000Z"), recent.Format(time.RFC3339), old, recent.Format(time.RFC3339))
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/events":
			if r.URL.Query().Get("fieldSelector") != "type=Warning" {
				t.Errorf("event selector missing: %s", r.URL)
			}
			return mockKubeJSON(200, events), nil
		case "/api/v1/pods":
			return mockKubeJSON(200, `{"items":[{"metadata":{"name":"worker","namespace":"ops","uid":"current"},
        "status":{"phase":"Running","containerStatuses":[{"name":"main","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}]}`), nil
		}
		return mockKubeJSON(200, `{"items":[]}`), nil
	})
	res, err := Diagnose(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	issues := res["items"].([]DiagIssue)
	if res["recentWarnings"] != 2 || len(issues) != 2 {
		t.Fatalf("expected two recent warning records, got %+v", res)
	}
	current, previous := issues[0], issues[1]
	if current.Category != "Pod" || current.ObjectUID != "current" || len(current.Events) != 1 {
		t.Fatalf("current pod: %+v", current)
	}
	if e := current.Events[0]; e.Reason != "BackOff" || e.Count != 14 || !e.LastSeen.Equal(recent) || e.Source != "kubelet" {
		t.Errorf("wrong event series: %+v", e)
	}
	if previous.Category != "Event" || previous.ObjectUID != "deleted" || previous.Severity != "info" || len(previous.Events) != 1 || previous.Events[0].Reason != "FailedMount" {
		t.Errorf("old pod event should remain historical: %+v", previous)
	}
	if raw, err := json.Marshal(res); err != nil || strings.Contains(string(raw), "private event details") {
		t.Error("unexpected event message or serialization error", err)
	}
}

func TestDiagnosisRolloutAndStorage(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/apis/apps/v1/deployments":
			return mockKubeJSON(200, `{"items":[
     {"metadata":{"name":"slow","namespace":"ops","generation":2},"spec":{"replicas":2},"status":{"observedGeneration":2,"readyReplicas":1,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded"}]}},
     {"metadata":{"name":"scaled-down","namespace":"ops"},"spec":{"replicas":0}}
    ]}`), nil
		case "/api/v1/persistentvolumeclaims":
			return mockKubeJSON(200, `{"items":[{"metadata":{"namespace":"ops","name":"db"},"status":{"phase":"Lost"}}]}`), nil
		case "/api/v1/persistentvolumes":
			return mockKubeJSON(200, `{"items":[{"metadata":{"name":"disk"},"status":{"phase":"Failed"}},{"metadata":{"name":"healthy"},"status":{"phase":"Bound"}}]}`), nil
		}
		return mockKubeJSON(200, `{"items":[]}`), nil
	})
	res, err := Diagnose(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{"Deployment/ops/slow": "ProgressDeadlineExceeded", "PVC/ops/db": "Lost", "PV/disk": "Failed"}
	for _, issue := range res["items"].([]DiagIssue) {
		reason, ok := expected[issue.Resource]
		if !ok || !strings.Contains(issue.Message+issue.Evidence, reason) || issue.Suggestion == "" {
			t.Errorf("unexpected risk or missing evidence: %+v", issue)
		}
		delete(expected, issue.Resource)
	}
	if len(expected) != 0 {
		t.Errorf("missing checks: %v", expected)
	}
}
