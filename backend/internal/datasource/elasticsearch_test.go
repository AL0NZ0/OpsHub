package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"opshub/internal/store"
)

const esReply = `{"took":12,"timed_out":false,"_shards":{"successful":2,"failed":0},"hits":{"total":{"value":10000,"relation":"gte"},"hits":[{"_index":"dw_syslog_2026.12.17","_id":"a","_source":{"message":"watch timeout","ident":"kubelet","pri":"131","pid":821},"sort":["1700000000123"]}]},"aggregations":{"timeline":{"buckets":[{"key":1700000000000,"doc_count":5}]}}}`

func TestESSearch(t *testing.T) {
	ds := &store.DataSource{URL: "https://search.example.test/prefix/", AuthType: "apikey", Extra: map[string]any{
		"timeoutSeconds": 12.0, "headers": map[string]any{"X-Tenant": "blue"}, "messageField": "log.text",
	}}
	cli, err := NewESClient(ds, "opaque")
	if err != nil {
		t.Fatal(err)
	}
	q := ESSearchRequest{Start: 1700000000000, End: 1700000900000, Keyword: "watch timeout", Mode: "all", Filters: []ESFilter{{Field: "ident", Value: "kubelet"}, {Field: "pri", Value: "131", Exclude: true}}, Size: 25, Offset: 50}
	cli.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/prefix/dw_syslog_*/_search" || r.URL.Query().Get("allow_no_indices") != "false" || r.Header.Get("Authorization") != "ApiKey opaque" || r.Header.Get("X-Tenant") != "blue" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("unexpected upstream request")
		}
		raw, _ := io.ReadAll(r.Body)
		for _, frag := range []string{`"gte":1700000000000`, `"lt":1700000900000`, `"size":25`, `"from":50`, `"fixed_interval":"10s"`, `"max":1700000899999`, `"timeout":"12000ms"`, `"log.text":{"operator":"and","query":"watch timeout"}`, `"match_phrase":{"ident":"kubelet"}`, `"must_not":[{"match_phrase":{"pri":"131"}}]`, `"sort":[{"@timestamp":{"format":"epoch_millis","order":"desc"}}]`} {
			if !strings.Contains(string(raw), frag) {
				t.Errorf("missing %s in %s", frag, raw)
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(esReply))}, nil
	})
	result, err := cli.Search(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 10000 || result.Relation != "gte" || result.Took != 12 || result.IntervalMS != 10000 || len(result.Items) != 1 || result.Items[0].Time != 1700000000123 || result.Items[0].Source["pri"] != "131" || len(result.Buckets) != 1 || result.Buckets[0].Count != 5 {
		t.Fatalf("bad result %+v", result)
	}
}

func TestESSearchField(t *testing.T) {
	opts, _ := ParseESOptions(map[string]any{"messageField": "log.text"})
	for _, tc := range []struct {
		name, mode, field, keyword, want string
	}{
		{"default phrase", "phrase", "", "watch timeout", `{"match_phrase":{"log.text":"watch timeout"}}`},
		{"default empty mode", "", "", "watch timeout", `{"match_phrase":{"log.text":"watch timeout"}}`},
		{"custom phrase", "phrase", " path ", "weather", `{"match_phrase":{"path":"weather"}}`},
		{"custom all", "all", "path", "weather aqi", `{"match":{"path":{"operator":"and","query":"weather aqi"}}}`},
		{"custom any", "any", "path", "weather aqi", `{"match":{"path":{"operator":"or","query":"weather aqi"}}}`},
		{"all fields phrase", "phrase", "*", "weather", `{"multi_match":{"fields":["*"],"lenient":true,"query":"weather","type":"phrase"}}`},
		{"all fields all", "all", "*", "weather aqi", `{"multi_match":{"fields":["*"],"lenient":true,"operator":"and","query":"weather aqi"}}`},
		{"all fields any", "any", "*", "weather aqi", `{"multi_match":{"fields":["*"],"lenient":true,"operator":"or","query":"weather aqi"}}`},
	} {
		q := ESSearchRequest{Start: 1, End: 99, Keyword: tc.keyword, Mode: tc.mode, Field: tc.field}
		body, _, err := q.build(opts)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Query struct {
				Bool struct {
					Filter []json.RawMessage `json:"filter"`
				} `json:"bool"`
			} `json:"query"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Query.Bool.Filter) != 2 {
			t.Fatalf("%s: unexpected query %s (%v)", tc.name, raw, err)
		}
		if got := string(parsed.Query.Bool.Filter[1]); got != tc.want {
			t.Errorf("%s: got %s want %s", tc.name, got, tc.want)
		}
	}
}

func TestESValidation(t *testing.T) {
	for _, pattern := range []string{"*", "_all", "../x", "logs*/_delete_by_query", "logs*,other", "log%2f", "host:log", "log?q=*", "Prod", ""} {
		if _, err := ParseESOptions(map[string]any{"indexPattern": pattern}); err == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	opts, _ := ParseESOptions(nil)
	for i, q := range []ESSearchRequest{
		{}, {Start: -1, End: 50}, {End: 7*86400000 + 1}, {End: 50, Mode: "dsl"}, {End: 50, Order: "random"},
		{End: 50, Size: 201}, {End: 50, Offset: -1}, {End: 50, Offset: 9901}, {End: 50, Size: -5},
		{End: 50, Filters: []ESFilter{{Field: "log.*", Value: "x"}}}, {End: 50, Filters: []ESFilter{{Field: "f", Value: " "}}},
		{End: 50, Filters: make([]ESFilter, 13)}, {End: 50, Keyword: strings.Repeat("中", 257)},
		{End: 50, Keyword: "x", Field: "log.*"}, {End: 50, Keyword: "x", Field: "a b"}, {End: 50, Keyword: "x", Field: "log."},
		{End: 50, Keyword: "x", Field: "../message"}, {End: 50, Keyword: "x", Field: strings.Repeat("a", 129)},
	} {
		if _, _, err := q.build(opts); err == nil {
			t.Errorf("accepted invalid query %d", i)
		}
	}
	for _, mode := range []string{"phrase", "any", "all"} {
		q := ESSearchRequest{Start: 1, End: 7*86400000 + 1, Mode: mode, Order: "asc", Keyword: `"},"script":{"source":"demo`}
		body, step, err := q.build(opts)
		if err != nil || step < 7200000 {
			t.Fatal(err, step)
		}
		raw, _ := json.Marshal(body)
		if strings.Contains(string(raw), `"script":`) {
			t.Fatal("unescaped keyword")
		}
	}
}

func TestESErrors(t *testing.T) {
	cli, _ := NewESClient(&store.DataSource{URL: "https://es.test"}, "")
	for _, tc := range []struct {
		code     int
		response string
		want     string
	}{
		{401, "private", "认证"}, {403, "private", "权限"}, {404, "private", "索引"}, {429, "private", "受限"}, {500, "private", "500"}, {400, "private", "查询"},
		{200, `{"private":true}`, "格式"}, {200, esReply + "private", "格式"},
		{200, strings.Replace(esReply, `"timed_out":false`, `"timed_out":true`, 1), "超时"},
		{200, strings.Replace(esReply, `"failed":0`, `"failed":1`, 1), "分片"},
	} {
		cli.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
		})
		_, err := cli.Test(t.Context())
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Errorf("HTTP %d: %v", tc.code, err)
		}
	}
	out, err := cli.Search(t.Context(), ESSearchRequest{End: 100})
	if err != nil || len(out.Warnings) != 1 {
		t.Fatal("missing partial warning", err)
	}
	cli.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("secret: %w", context.Canceled) })
	if _, err := cli.Test(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation")
	}
}

func TestESConnectionProbe(t *testing.T) {
	for _, auth := range []string{"basic", "bearer", "none"} {
		cli, err := NewESClient(&store.DataSource{URL: "https://es.test", AuthType: auth, Username: "test", InsecureTLS: true}, "secret")
		if err != nil || cli.http.CheckRedirect(nil, nil) != http.ErrUseLastResponse || cli.http.Timeout != 30*time.Second {
			t.Fatalf("client: %v", err)
		}
		cli.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"size":0`) || !strings.Contains(string(raw), `"exists":{"field":"message"}`) || r.URL.Path != "/dw_syslog_*/_search" {
				t.Fatal("test must be a zero hit search")
			}
			header := r.Header.Get("Authorization")
			if auth == "basic" && !strings.HasPrefix(header, "Basic ") || auth == "bearer" && header != "Bearer secret" || auth == "none" && header != "" {
				t.Fatal("invalid auth type", auth)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"hits":{"total":{"relation":"eq","value":0},"hits":[]},"aggregations":{"timeline":{"buckets":[]}}}`))}, nil
		})
		if res, err := cli.Test(t.Context()); err != nil || res["ok"] != true || res["indexPattern"] != "dw_syslog_*" {
			t.Fatal(res, err)
		}
	}
}

func TestESPreserveLargeIDs(t *testing.T) {
	source := map[string]any{"trace": map[string]any{"ids": []any{json.Number("9007199254740992"), json.Number("18446744073709551615")}}, "pid": json.Number("9007199254740991"), "time": json.Number("0.24387900000012")}
	preserveLogIDs(source)
	raw, err := json.Marshal(source)
	if err != nil || string(raw) != `{"pid":9007199254740991,"time":0.24387900000012,"trace":{"ids":["9007199254740992","18446744073709551615"]}}` {
		t.Fatalf("unexpected ID conversion %s", raw)
	}
}
