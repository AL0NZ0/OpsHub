package kube

import (
	"encoding/json"
	"errors"
	"io"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"net/http"
	"strings"
	"testing"
)

func TestChangeNodeLabel(t *testing.T) {
	const key = "ops.example.com/pool"
	empty, blue, bad := "", "blue", "bad value"
	for _, tt := range []struct {
		name   string
		change NodeLabelChange
		status string
	}{
		{"add", NodeLabelChange{"uid", "add", key, &blue}, "patch"},
		{"empty", NodeLabelChange{"uid", "add", key, &empty}, "patch"},
		{"delete-empty", NodeLabelChange{"uid", "remove", "role", &empty}, "patch"},
		{"delete", NodeLabelChange{"uid", "remove", "env", &blue}, "patch"},
		{"exists", NodeLabelChange{"uid", "add", "role", &blue}, "conflict"},
		{"stale", NodeLabelChange{"uid", "remove", "env", &empty}, "conflict"},
		{"missing", NodeLabelChange{"uid", "remove", key, &empty}, "conflict"},
		{"recreated", NodeLabelChange{"other", "add", key, &blue}, "conflict"},
		{"invalid-key", NodeLabelChange{"uid", "add", "a/b/c", &blue}, "invalid"},
		{"invalid-value", NodeLabelChange{"uid", "add", key, &bad}, "invalid"},
		{"missing-value", NodeLabelChange{"uid", "remove", "role", nil}, "invalid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			patches := 0
			c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/v1/nodes/worker-01" || tt.status == "invalid" {
					t.Fatalf("unexpected request %v", r.URL)
				}
				if r.Method == "PATCH" {
					patches++
					var body struct {
						Metadata struct {
							ResourceVersion string
							Labels          map[string]any
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					got, found := body.Metadata.Labels[tt.change.Key]
					var want any
					if tt.change.Action == "add" {
						want = *tt.change.Value
					}
					if !found || got != want || len(body.Metadata.Labels) != 1 || body.Metadata.ResourceVersion != "42" || r.Header.Get("Content-Type") != "application/merge-patch+json" {
						t.Fatalf("bad patch %+v", body)
					}
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"metadata":{"uid":"uid","resourceVersion":"42","labels":{"role":"","env":"blue"}}}`))}, nil
			})
			_, err := ChangeNodeLabel(t.Context(), c, "worker-01", tt.change)
			if tt.status == "patch" {
				if patches != 1 || err != nil {
					t.Fatal(patches, err)
				}
				return
			}
			if patches != 0 || tt.status == "invalid" && !errors.Is(err, ErrBadRequest) || tt.status == "conflict" && !apierrors.IsConflict(err) {
				t.Fatal(patches, err)
			}
		})
	}
}
