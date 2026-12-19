package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"opshub/internal/store"
)

func TestLokiSearch(t *testing.T) {
	ds := &store.DataSource{URL: "https://loki.example.test/prefix/", AuthType: "bearer", Extra: map[string]any{
		"timeoutSeconds": 12.0, "headers": map[string]any{"X-Scope-OrgID": "team-a"},
	}}
	cli, err := NewLokiClient(ds, "opaque")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	cli.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer opaque" || r.Header.Get("X-Scope-OrgID") != "team-a" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected headers: %v", r.Header)
		}
		if r.URL.Path == "/prefix/loki/api/v1/query_range" {
			q := r.URL.Query()
			if q.Get("start") != "1700000000000000000" || q.Get("end") != "1700000059999999999" {
				t.Errorf("unexpected time range: %s", r.URL.RawQuery)
			}
			query := q.Get("query")
			mu.Lock()
			defer mu.Unlock()
			if q.Get("step") == "" {
				seen["logs"] = true
				if q.Get("limit") != "3" || q.Get("direction") != "backward" {
					t.Errorf("unexpected log paging: %s", r.URL.RawQuery)
				}
				if query != `{app="web", env!="dev"} |= "timeout" |= "500"` {
					t.Errorf("unexpected LogQL: %s", query)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"app":"web","env":"prod","pod":"a"},"values":[["1700000001000000000","line one"],["1700000005000000000","line three"]]},{"stream":{"app":"web","env":"prod","pod":"b"},"values":[["1700000003000000000","line two"],["1700000005000000000","line four"]]}]}}`))}, nil
			}
			seen["buckets"] = true
			if q.Get("step") != "1" || query != `sum(count_over_time({app="web", env!="dev"} |= "timeout" |= "500" [1s]))` {
				t.Errorf("unexpected histogram query: %s", r.URL.RawQuery)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[["1700000000","3"],["1700000001","5"]]}]}}`))}, nil
		}
		if r.URL.Path == "/prefix/loki/api/v1/query" {
			q := r.URL.Query()
			mu.Lock()
			seen["total"] = true
			mu.Unlock()
			if q.Get("time") != "1700000059999999999" || q.Get("query") != `sum(count_over_time({app="web", env!="dev"} |= "timeout" |= "500" [60s]))` {
				t.Errorf("unexpected total query: %s", r.URL.RawQuery)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":["1700000059","12"]}]}}`))}, nil
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	q := LokiSearchRequest{
		Start: 1700000000000, End: 1700000060000, Keyword: "timeout 500", Mode: "all",
		Filters: []LokiLabelFilter{{Label: "app", Value: "web"}, {Label: "env", Value: "dev", Exclude: true}},
		Size:    2, Offset: 1,
	}
	result, err := cli.Search(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 12 || result.Relation != "eq" || result.IntervalMs != 1000 || result.Query != `{app="web", env!="dev"} |= "timeout" |= "500"` {
		t.Fatalf("bad result metadata: %+v", result)
	}
	if len(result.Buckets) != 2 || result.Buckets[0].Time != 1700000000000 || result.Buckets[0].Count != 3 || result.Buckets[1].Count != 5 {
		t.Fatalf("bad buckets: %+v", result.Buckets)
	}
	if len(result.Items) != 2 || result.Items[0].Time != 1700000005000 || result.Items[1].Time != 1700000003000 {
		t.Fatalf("bad paging items: %+v", result.Items)
	}
	if result.Items[0].Line != "line four" || result.Items[0].Stream["pod"] != "b" || result.Items[0].ID == "" {
		t.Fatalf("bad item: %+v", result.Items[0])
	}
	if len(seen) != 3 {
		t.Fatal("not all Loki requests executed", seen)
	}
}

func TestLokiBuildValidation(t *testing.T) {
	for i, q := range []LokiSearchRequest{
		{Start: -1, End: 50}, {Start: 0, End: 0}, {Start: 0, End: 50, Order: "random"},
		{Start: 0, End: 7*86400000 + 1}, {Start: maxLokiTimestampMs - 1000, End: maxLokiTimestampMs + 1},
		{Start: 0, End: 50, Mode: "dsl"}, {Start: 0, End: 50, Size: 201}, {Start: 0, End: 50, Size: -5},
		{Start: 0, End: 50, Offset: -1}, {Start: 0, End: 50, Offset: 999, Size: 2},
		{Start: 0, End: 50, Filters: []LokiLabelFilter{{Label: "app-name", Value: "x"}}},
		{Start: 0, End: 50, Filters: []LokiLabelFilter{{Label: "__name__", Value: "x"}}},
		{Start: 0, End: 50, Filters: []LokiLabelFilter{{Label: "app", Value: " "}}},
		{Start: 0, End: 50, Filters: []LokiLabelFilter{{Label: "app", Value: "a\nb"}}},
		{Start: 0, End: 50, Filters: []LokiLabelFilter{{Label: "app", Value: strings.Repeat("中", 257)}}},
		{Start: 0, End: 50, Filters: make([]LokiLabelFilter, 13)},
		{Start: 0, End: 50, Keyword: strings.Repeat("中", 257)},
	} {
		if _, err := q.build(); err == nil {
			t.Errorf("accepted invalid query %d", i)
		}
	}
	expr, err := LokiSearchRequest{Start: 0, End: 60_000}.build()
	if err != nil || expr != defaultLokiJobMatcher {
		t.Fatalf("default selector: %q %v", expr, err)
	}
	expr, err = LokiSearchRequest{Start: 0, End: 60_000, Keyword: "a b", Mode: "any"}.build()
	if err != nil || expr != `{job=~".+"} |~ "a|b"` {
		t.Fatalf("any mode: %q %v", expr, err)
	}
	keyword := `"} |= "secret\x`
	expr, err = LokiSearchRequest{Start: 0, End: 60_000, Keyword: keyword, Mode: "phrase"}.build()
	if err != nil || expr != defaultLokiJobMatcher+" |= "+strconv.Quote(keyword) {
		t.Fatalf("keyword not escaped: %q %v", expr, err)
	}
	expr, err = LokiSearchRequest{Start: 0, End: 60_000, Keyword: "", Mode: "all"}.build()
	if err != nil || expr != defaultLokiJobMatcher {
		t.Fatalf("empty all mode: %q %v", expr, err)
	}
}

func TestLokiLabelsAndProbe(t *testing.T) {
	cli, err := NewLokiClient(&store.DataSource{URL: "https://loki.test", AuthType: "basic", Username: "u"}, "p")
	if err != nil {
		t.Fatal(err)
	}
	cli.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		user, pass, _ := r.BasicAuth()
		if user != "u" || pass != "p" {
			t.Fatal("missing basic auth")
		}
		switch r.URL.Path {
		case "/loki/api/v1/labels":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":["job","app"]}`))}, nil
		case "/loki/api/v1/label/app/values":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"values":["api","web"]}}`))}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	labels, err := cli.Labels(t.Context())
	if err != nil || strings.Join(labels, ",") != "app,job" {
		t.Fatal(labels, err)
	}
	values, err := cli.LabelValues(t.Context(), "app")
	if err != nil || strings.Join(values, ",") != "api,web" {
		t.Fatal(values, err)
	}
	if _, err := cli.LabelValues(t.Context(), "../x"); err == nil {
		t.Fatal("invalid label accepted")
	}
	res, err := cli.Test(t.Context())
	if err != nil || res["ok"] != true || res["type"] != "loki" || !strings.Contains(fmt.Sprint(res["message"]), "2") {
		t.Fatal(res, err)
	}
}

func TestLokiErrors(t *testing.T) {
	cli, _ := NewLokiClient(&store.DataSource{URL: "https://loki.test"}, "")
	for _, tc := range []struct {
		code     int
		response string
		want     string
	}{
		{400, "private", "拒绝查询"}, {401, "private", "认证"}, {403, "private", "权限"}, {404, "private", "未找到"},
		{429, "private", "受限"}, {500, "private", "500"}, {408, "private", "超时"},
		{200, `{"private":true}`, "格式"}, {200, `{"status":"error","error":"private"}`, "查询失败"},
		{200, `{"status":"success","data":"bad"}`, "格式"},
	} {
		cli.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
		})
		_, err := cli.Test(t.Context())
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Errorf("HTTP %d: %v", tc.code, err)
		}
	}
	cli.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("secret: %w", context.Canceled)
	})
	if _, err := cli.Test(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation")
	}
	cli.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	if _, err := cli.Test(t.Context()); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatal("deadline not mapped", err)
	}
}

func TestLokiResponseParsing(t *testing.T) {
	q := LokiSearchRequest{Start: 0, End: 60_000, Size: 10}
	cli, _ := NewLokiClient(&store.DataSource{URL: "https://loki.test"}, "")
	cli.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/loki/api/v1/query_range" {
			if r.URL.Query().Get("step") != "" {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[["0.5","bad"]}]}}`))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"a":"b"},"values":[["bad","x"]]}]}}`))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":["1","oops"]}]}}`))}, nil
	})
	if _, err := cli.Search(t.Context(), q); err == nil || !strings.Contains(err.Error(), "Loki") {
		t.Fatal("bad timestamp not rejected", err)
	}
	raw, _ := json.Marshal(map[string]any{"ok": true})
	if string(raw) != `{"ok":true}` {
		t.Fatal("unexpected json helper")
	}
}
