package kube

import (
	"net/http"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

func TestEventRowsSortBeforeLimit(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	items := make([]corev1.Event, 500)
	for i := range items {
		items[i].LastTimestamp = metav1.NewTime(base)
	}
	recent := base.Add(time.Minute + 123*time.Microsecond)
	items = append(items,
		corev1.Event{Reason: "Series", LastTimestamp: metav1.NewTime(base.Add(-time.Hour)), Count: 3,
			Series: &corev1.EventSeries{LastObservedTime: metav1.NewMicroTime(recent), Count: 22}, ReportingController: "scheduler"},
		corev1.Event{Reason: "Single", EventTime: metav1.NewMicroTime(base.Add(time.Minute)),
			Source: corev1.EventSource{Component: "kubelet", Host: "worker"}},
		corev1.Event{Reason: "Created", ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(base.Add(time.Second))}},
	)
	rows := eventsToRows(items)
	if len(rows) != 500 || rows[0]["reason"] != "Series" || rows[1]["reason"] != "Single" || rows[2]["reason"] != "Created" {
		t.Fatalf("latest observations not preserved, %d rows", len(rows))
	}
	if r := rows[0]; r["lastSeen"] != recent.Format(time.RFC3339Nano) || r["count"] != int32(22) || r["source"] != "scheduler" {
		t.Errorf("series: %+v", r)
	}
	if r := rows[1]; r["count"] != int32(1) || r["source"] != "kubelet worker" {
		t.Errorf("single event: %+v", r)
	}
}

func TestEventSelectors(t *testing.T) {
	for _, tc := range []struct{ typ, uid, want string }{
		{"", "", ""},
		{"Warning", "", "type=Warning"},
		{"Normal", "", "type=Normal"},
		{"", "current", "involvedObject.uid=current"},
		{"Warning", "current", "type=Warning,involvedObject.uid=current"},
		{"Warning", "x,type=Normal", `type=Warning,involvedObject.uid=x\,type\=Normal`},
	} {
		t.Run(tc.want, func(t *testing.T) {
			c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces/ops/events" || r.URL.Query().Get("fieldSelector") != tc.want {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				return mockKubeJSON(200, `{"items":[]}`), nil
			})
			var err error
			if tc.uid == "" {
				_, err = Events(t.Context(), c, "ops", tc.typ)
			} else {
				_, err = EventsForObject(t.Context(), c, "ops", tc.typ, tc.uid)
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPodDetailEventsUseCurrentUID(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ops/pods/worker":
			return mockKubeJSON(200, `{"metadata":{"namespace":"ops","name":"worker","uid":"current"}}`), nil
		case "/api/v1/namespaces/ops/events":
			sel, err := fields.ParseSelector(r.URL.Query().Get("fieldSelector"))
			if err != nil {
				return nil, err
			}
			if uid, ok := sel.RequiresExactMatch("involvedObject.uid"); !ok || uid != "current" {
				t.Errorf("wrong pod selector: %s", sel)
			}
			return mockKubeJSON(200, `{"items":[{"involvedObject":{"kind":"Pod","name":"worker","uid":"current"}}]}`), nil
		}
		t.Errorf("unexpected path: %s", r.URL)
		return mockKubeJSON(404, `{}`), nil
	})
	pod, err := PodDetail(t.Context(), c, "ops", "worker")
	if err != nil {
		t.Fatal(err)
	}
	if got := pod["events"].([]map[string]any); len(got) != 1 || got[0]["objectUID"] != "current" {
		t.Fatalf("missing pod event UID: %+v", got)
	}
}
