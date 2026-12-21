// Package datasource 封装各类型数据源（Prometheus / Elasticsearch）的访问逻辑。
// 每个类型一个文件、一套独立客户端；通用 CRUD 与认证信息由 store.DataSource 统一承载。
package datasource

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"opshub/internal/store"
)

// QueryError 表示数据源返回的业务/语法错误（如 PromQL 解析失败），API 层映射为 400。
type QueryError struct{ Message string }

func (e *QueryError) Error() string { return e.Message }

// UpstreamError 表示连接失败或上游返回了非预期响应，API 层映射为 502。
type UpstreamError struct {
	Message string
	cause   error
}

func (e *UpstreamError) Unwrap() error { return e.cause }

func (e *UpstreamError) Error() string { return e.Message }

// PromQueryResult 是归一化后的查询结果：matrix / vector / scalar / string 统一成 series + points，
// 前端图表与表格只需处理这一种结构。
type PromQueryResult struct {
	ResultType string       `json:"resultType"`
	Series     []PromSeries `json:"series"`
	Stats      PromStats    `json:"stats"`
	Warnings   []string     `json:"warnings,omitempty"`
	Infos      []string     `json:"infos,omitempty"`
}

type PromSeries struct {
	Metric map[string]string `json:"metric"`
	Points []PromPoint       `json:"points"`
}

type PromPoint struct {
	T float64 `json:"t"`
	V string  `json:"v"`
}

type PromStats struct {
	DurationMs  int64 `json:"durationMs"`
	SeriesCount int   `json:"seriesCount"`
	PointCount  int   `json:"pointCount"`
}

// PromClient 是 Prometheus HTTP API 客户端（兼容 Prometheus / VictoriaMetrics / Mimir / Thanos 等）。
type PromClient struct {
	baseURL string
	http    *http.Client
	headers map[string]string
	user    string
	pass    string
	bearer  string
}

// 连接池只按 TLS 策略隔离，认证和自定义头仍逐请求设置。
func newDataSourceTransport(insecure bool) *http.Transport {
	return &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // 由数据源配置决定
		Proxy:           http.ProxyFromEnvironment,
		MaxIdleConns:    64, MaxIdleConnsPerHost: 16,
		IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
	}
}

var (
	dsTransport         = newDataSourceTransport(false)
	dsInsecureTransport = newDataSourceTransport(true)
	errPromAuth         = errors.New("数据源认证失败")
)

func dataSourceHTTP(ds *store.DataSource) *http.Client {
	timeout := 30 * time.Second
	if v, ok := toFloat(ds.Extra["timeoutSeconds"]); ok && v >= 1 && v <= 300 {
		timeout = time.Duration(v) * time.Second
	}
	tr := dsTransport
	if ds.InsecureTLS {
		tr = dsInsecureTransport
	}
	return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		// 不向重定向地址转交认证头、租户头或查询内容。
		return http.ErrUseLastResponse
	}}
}

// NewPromClient 依据数据源的地址、认证方式与 Extra 选项构建客户端。
// Extra 约定：timeoutSeconds(number)、headers(object<string,string>)。
func NewPromClient(ds *store.DataSource, secret string) *PromClient {
	c := &PromClient{
		baseURL: strings.TrimRight(ds.URL, "/"),
		http:    dataSourceHTTP(ds),
		headers: map[string]string{},
	}
	switch ds.AuthType {
	case "basic":
		c.user = ds.Username
		c.pass = secret
	case "bearer":
		c.bearer = secret
	}
	if raw, ok := ds.Extra["headers"]; ok {
		switch h := raw.(type) {
		case map[string]any:
			for k, v := range h {
				if ks := strings.TrimSpace(k); ks != "" {
					c.headers[ks] = fmt.Sprint(v)
				}
			}
		case map[string]string:
			for k, v := range h {
				if ks := strings.TrimSpace(k); ks != "" {
					c.headers[ks] = v
				}
			}
		}
	}
	return c
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func (p *PromClient) newRequest(ctx context.Context, path string, params url.Values) (*http.Request, error) {
	full := p.baseURL + path
	if len(params) > 0 {
		full += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, &UpstreamError{Message: "数据源地址不合法: " + err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range p.headers {
		req.Header.Set(k, v)
	}
	if p.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+p.bearer)
	} else if p.user != "" || p.pass != "" {
		req.SetBasicAuth(p.user, p.pass)
	}
	return req, nil
}

type promEnvelope struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Warnings  []string        `json:"warnings"`
	Infos     []string        `json:"infos"`
}

// getData 调用 Prometheus HTTP API 并解析统一信封，返回 data 与 warnings/infos。
func (p *PromClient) getData(ctx context.Context, path string, params url.Values, dst any) (warnings, infos []string, err error) {
	req, err := p.newRequest(ctx, path, params)
	if err != nil {
		return nil, nil, err
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, nil, &UpstreamError{Message: "连接 Prometheus 失败: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, nil, &UpstreamError{Message: fmt.Sprintf("数据源认证失败（HTTP %d），请检查账号密码 / Token / 自定义请求头", resp.StatusCode), cause: errPromAuth}
	}
	const maxResponse = 32 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, nil, &UpstreamError{Message: "读取 Prometheus 响应失败: " + err.Error()}
	}
	if len(body) > maxResponse {
		return nil, nil, &UpstreamError{Message: "Prometheus 响应超过 32 MiB，请缩小时间范围或增加过滤条件"}
	}
	var env promEnvelope
	jerr := json.Unmarshal(body, &env)
	if jerr == nil && env.Status == "error" && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
		msg := strings.TrimSpace(env.Error)
		if msg == "" {
			msg = fmt.Sprintf("Prometheus 返回错误（HTTP %d）", resp.StatusCode)
		}
		return nil, nil, &QueryError{Message: msg}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(strings.ReplaceAll(string(body[:min(len(body), 512)]), "\n", " "))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		return nil, nil, &UpstreamError{Message: fmt.Sprintf("Prometheus 返回 HTTP %d: %s", resp.StatusCode, snippet)}
	}
	if jerr != nil {
		return nil, nil, &UpstreamError{Message: "Prometheus 响应不是合法 JSON，请确认地址是 Prometheus HTTP API（默认端口 9090）"}
	}
	if env.Status != "success" {
		return nil, nil, &UpstreamError{Message: fmt.Sprintf("Prometheus 返回了未知状态: %s", env.Status)}
	}
	if dst != nil && len(env.Data) > 0 {
		if jerr := json.Unmarshal(env.Data, dst); jerr != nil {
			return nil, nil, &UpstreamError{Message: "解析 Prometheus 响应失败: " + jerr.Error()}
		}
	}
	return env.Warnings, env.Infos, nil
}

// Test 测试连接：优先读取 buildinfo 获取版本；失败时回退 /-/healthy 探活。
func (p *PromClient) Test(ctx context.Context) (map[string]any, error) {
	var bi struct {
		Version   string `json:"version"`
		Revision  string `json:"revision"`
		Branch    string `json:"branch"`
		GoVersion string `json:"goVersion"`
	}
	_, _, err := p.getData(ctx, "/api/v1/status/buildinfo", nil, &bi)
	if err == nil {
		return map[string]any{"ok": true, "version": bi.Version, "revision": bi.Revision, "goVersion": bi.GoVersion}, nil
	}
	if errors.Is(err, errPromAuth) || ctx.Err() != nil {
		return nil, err
	}
	// 某些兼容实现没有 buildinfo，退回健康检查
	if herr := p.health(ctx); herr == nil {
		return map[string]any{"ok": true, "version": ""}, nil
	}
	return nil, err
}

func (p *PromClient) health(ctx context.Context) error {
	req, err := p.newRequest(ctx, "/-/healthy", nil)
	if err != nil {
		return err
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &UpstreamError{Message: fmt.Sprintf("健康检查返回 HTTP %d", resp.StatusCode)}
	}
	return nil
}

// 外层 json.Unmarshal 已校验 JSON 语法。时间戳是数字，可在第一个逗号处拆分，
// 避免为矩阵中的每一个采样点再构造三次 JSON 解码器。
func parsePair(raw json.RawMessage) (PromPoint, error) {
	invalid := func() (PromPoint, error) {
		return PromPoint{}, &UpstreamError{Message: "解析 Prometheus 数据点失败"}
	}
	if len(raw) < 5 || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return invalid()
	}
	stamp, value, ok := bytes.Cut(raw[1:len(raw)-1], []byte(","))
	if !ok {
		return invalid()
	}
	t, err := strconv.ParseFloat(string(bytes.TrimSpace(stamp)), 64)
	if err != nil {
		return invalid()
	}
	value = bytes.TrimSpace(value)
	var v string
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		inner := value[1 : len(value)-1]
		if bytes.IndexAny(inner, `\"`) < 0 {
			v = string(inner)
		} else if err := json.Unmarshal(value, &v); err != nil {
			return invalid()
		}
	} else {
		f, err := strconv.ParseFloat(string(value), 64)
		if err != nil {
			return invalid()
		}
		v = strconv.FormatFloat(f, 'g', -1, 64)
	}
	return PromPoint{T: t, V: v}, nil
}

func cleanMetric(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// convertResult 把 Prometheus 的 matrix/vector/scalar/string 统一转换为 series 列表。
func convertResult(resultType string, raw json.RawMessage) ([]PromSeries, error) {
	switch resultType {
	case "matrix":
		var items []struct {
			Metric map[string]string `json:"metric"`
			Values []json.RawMessage `json:"values"`
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, &UpstreamError{Message: "解析矩阵结果失败: " + err.Error()}
		}
		out := make([]PromSeries, 0, len(items))
		for _, it := range items {
			pts := make([]PromPoint, 0, len(it.Values))
			for _, pv := range it.Values {
				pt, err := parsePair(pv)
				if err != nil {
					return nil, err
				}
				pts = append(pts, pt)
			}
			out = append(out, PromSeries{Metric: cleanMetric(it.Metric), Points: pts})
		}
		return out, nil
	case "vector":
		var items []struct {
			Metric map[string]string `json:"metric"`
			Value  json.RawMessage   `json:"value"`
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, &UpstreamError{Message: "解析向量结果失败: " + err.Error()}
		}
		out := make([]PromSeries, 0, len(items))
		for _, it := range items {
			pt, err := parsePair(it.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, PromSeries{Metric: cleanMetric(it.Metric), Points: []PromPoint{pt}})
		}
		return out, nil
	case "scalar", "string":
		pt, err := parsePair(raw)
		if err != nil {
			return nil, err
		}
		return []PromSeries{{Metric: map[string]string{}, Points: []PromPoint{pt}}}, nil
	default:
		return nil, &UpstreamError{Message: "不支持的 Prometheus 结果类型: " + resultType}
	}
}

func (p *PromClient) runQuery(ctx context.Context, path string, params url.Values) (*PromQueryResult, error) {
	start := time.Now()
	var data struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	warnings, infos, err := p.getData(ctx, path, params, &data)
	if err != nil {
		return nil, err
	}
	series, err := convertResult(data.ResultType, data.Result)
	if err != nil {
		return nil, err
	}
	pts := 0
	for _, s := range series {
		pts += len(s.Points)
	}
	return &PromQueryResult{
		ResultType: data.ResultType,
		Series:     series,
		Stats: PromStats{
			DurationMs:  time.Since(start).Milliseconds(),
			SeriesCount: len(series),
			PointCount:  pts,
		},
		Warnings: warnings,
		Infos:    infos,
	}, nil
}

// InstantQuery 执行瞬时查询（Prometheus /api/v1/query）。
func (p *PromClient) InstantQuery(ctx context.Context, expr string, ts time.Time) (*PromQueryResult, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, &QueryError{Message: "查询语句不能为空"}
	}
	q := url.Values{}
	q.Set("query", expr)
	q.Set("time", formatUnix(ts))
	return p.runQuery(ctx, "/api/v1/query", q)
}

// RangeQuery 执行区间查询（Prometheus /api/v1/query_range），start/end/step 单位均为秒。
func (p *PromClient) RangeQuery(ctx context.Context, expr string, start, end, step float64) (*PromQueryResult, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, &QueryError{Message: "查询语句不能为空"}
	}
	if start <= 0 || end <= 0 {
		return nil, &QueryError{Message: "缺少 start / end 时间范围"}
	}
	if end <= start {
		return nil, &QueryError{Message: "结束时间必须晚于开始时间"}
	}
	if step <= 0 {
		step = autoStep(end - start)
	}
	if (end-start)/step >= 11000 {
		return nil, &QueryError{Message: fmt.Sprintf("时间范围与步长组合产生约 %d 个数据点（上限 11000），请增大步长或缩小时间范围", int((end-start)/step)+1)}
	}
	q := url.Values{}
	q.Set("query", expr)
	q.Set("start", formatUnixFloat(start))
	q.Set("end", formatUnixFloat(end))
	q.Set("step", formatUnixFloat(step))
	return p.runQuery(ctx, "/api/v1/query_range", q)
}

func formatUnix(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixNano())/1e9, 'f', 3, 64)
}

func formatUnixFloat(sec float64) string {
	return strconv.FormatFloat(sec, 'f', 3, 64)
}

// autoStep 在未指定步长时按目标约 250 个点推算一个“整齐”的步长（秒）。
func autoStep(span float64) float64 {
	if span <= 0 {
		return 15
	}
	raw := span / 250
	candidates := []float64{1, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 21600, 43200, 86400, 604800}
	for _, c := range candidates {
		if c >= raw {
			return c
		}
	}
	return 604800
}

// Labels 返回全部标签名（/api/v1/labels）。
func (p *PromClient) Labels(ctx context.Context) ([]string, error) {
	var out []string
	_, _, err := p.getData(ctx, "/api/v1/labels", nil, &out)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// LabelValues 返回指定标签的值列表（/api/v1/label/<name>/values）。
// matches 非空时透传为 match[] 参数（PromQL 序列选择器），用于 Grafana 模板变量 label_values(metric, label)。
func (p *PromClient) LabelValues(ctx context.Context, name string, matches []string) ([]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, &QueryError{Message: "缺少标签名"}
	}
	var params url.Values
	for _, m := range matches {
		if m = strings.TrimSpace(m); m != "" {
			if params == nil {
				params = url.Values{}
			}
			params.Add("match[]", m)
		}
	}
	var out []string
	_, _, err := p.getData(ctx, "/api/v1/label/"+url.PathEscape(name)+"/values", params, &out)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// Metrics 返回全部指标名（即 __name__ 标签的值列表）。
func (p *PromClient) Metrics(ctx context.Context) ([]string, error) {
	return p.LabelValues(ctx, "__name__", nil)
}

// Metadata 返回指标元数据（类型/说明/单位）。部分兼容实现不支持时返回空 map 而不报错。
func (p *PromClient) Metadata(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := p.getData(ctx, "/api/v1/metadata", nil, &out)
	if err != nil {
		if _, ok := err.(*QueryError); !ok {
			if _, ok := err.(*UpstreamError); ok {
				return map[string]any{}, nil
			}
		}
		return map[string]any{}, nil
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}
