package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"opshub/internal/store"
)

func BenchmarkMatrix(b *testing.B) {
	raw := json.RawMessage(`[{"metric":{"job":"web"},"values":[` + strings.Repeat(`[1700000000.125,"1.25"],`, 9999) + `[1700000001,"NaN"]]}]`)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := convertResult("matrix", raw); err != nil {
			b.Fatal(err)
		}
	}
}

func TestConvertResult(t *testing.T) {
	for _, tc := range []struct{ kind, raw, want string }{
		{"matrix", `[{"values":[[12.25, "NaN"]]}]`, "NaN"},
		{"vector", `[{"metric":{"job":"web"},"value":[12.25, 4.5]}]`, "4.5"},
		{"scalar", `[12.25,"+Inf"]`, "+Inf"},
		{"string", `[12.25,"a, b\nc"]`, "a, b\nc"},
	} {
		rows, err := convertResult(tc.kind, json.RawMessage(tc.raw))
		if err != nil || len(rows) != 1 || len(rows[0].Points) != 1 || rows[0].Points[0] != (PromPoint{12.25, tc.want}) || rows[0].Metric == nil {
			t.Errorf("%s = %+v, %v", tc.kind, rows, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestQueryErrors(t *testing.T) {
	for _, tc := range []struct {
		code     int
		body     string
		queryErr bool
	}{
		{422, `{"status":"error","error":"bad expression"}`, true},
		{403, `{"status":"error","error":"denied"}`, false},
		{500, `{"status":"error","error":"server error"}`, false},
		{200, `not json`, false},
	} {
		c := NewPromClient(&store.DataSource{URL: "https://prom.test"}, "")
		calls := 0
		c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		_, err := c.RangeQuery(context.Background(), "up", 1, 1000, 15)
		var qe *QueryError
		if err == nil || errors.As(err, &qe) != tc.queryErr {
			t.Errorf("HTTP %d: %T %v", tc.code, err, err)
		}
		if tc.code == 403 {
			_, _ = c.Test(context.Background())
			if calls != 2 {
				t.Errorf("unexpected health fallback on 403, calls=%d", calls)
			}
		}
	}
}

func TestInvalidSamples(t *testing.T) {
	for _, raw := range []string{`[1]`, `[1,null]`, `[1,"x","y"]`, `[null,"1"]`, `[1,{}]`} {
		if _, err := convertResult("scalar", json.RawMessage(raw)); err == nil {
			t.Errorf("invalid sample accepted: %s", raw)
		}
	}
}

func TestRangePointLimitIncludesEndpoints(t *testing.T) {
	c := NewPromClient(&store.DataSource{URL: "https://prom.test"}, "")
	calls := 0
	c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))}, nil
	})
	if _, err := c.RangeQuery(t.Context(), "up", 1, 11000, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RangeQuery(t.Context(), "up", 1, 11001, 1); err == nil || calls != 1 {
		t.Fatalf("point limit not enforced: calls=%d err=%v", calls, err)
	}
}
