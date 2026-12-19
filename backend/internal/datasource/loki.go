package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"opshub/internal/store"
)

const (
	maxLokiRangeMs        = 7 * 86400000
	maxLokiWindow         = 1000
	maxLokiResponseBytes  = 16 << 20
	maxLokiTimestampMs    = int64(9223372036854) // int64 纳秒时间戳可表示的最大毫秒数（约 2262 年）
	maxLokiKeywordRunes   = 256
	maxLokiFilters        = 12
	defaultLokiPageSize   = 100
	maxLokiPageSize       = 200
	defaultLokiJobMatcher = `{job=~".+"}`
)

var lokiLabelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

type LokiLabelFilter struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Exclude bool   `json:"exclude"`
}

type LokiSearchRequest struct {
	Start   int64             `json:"start"`
	End     int64             `json:"end"`
	Keyword string            `json:"keyword"`
	Mode    string            `json:"mode"`
	Filters []LokiLabelFilter `json:"filters"`
	Size    int               `json:"size"`
	Offset  int               `json:"offset"`
	Order   string            `json:"order"`
}

type LokiLog struct {
	ID     string            `json:"id"`
	Stream map[string]string `json:"stream"`
	Time   int64             `json:"time"`
	Line   string            `json:"line"`
}

type LokiBucket struct {
	Time  int64 `json:"time"`
	Count int64 `json:"count"`
}

type LokiSearchResult struct {
	Total      int64        `json:"total"`
	Relation   string       `json:"relation"`
	Took       int64        `json:"took"`
	IntervalMs int64        `json:"intervalMs"`
	Buckets    []LokiBucket `json:"buckets"`
	Items      []LokiLog    `json:"items"`
	Query      string       `json:"query"`
	Warnings   []string     `json:"warnings,omitempty"`
}

type LokiClient struct {
	baseURL string
	http    *http.Client
	headers http.Header
}

func validLokiLabelName(name string) bool {
	return lokiLabelNameRE.MatchString(name) && !strings.HasPrefix(name, "__")
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// NewLokiClient 依据数据源配置构建 Loki HTTP API 客户端；仅请求配置地址下的 /loki/api/v1 路径并禁用重定向。
func NewLokiClient(ds *store.DataSource, secret string) (*LokiClient, error) {
	client := dataSourceHTTP(ds)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := strings.TrimRight(ds.URL, "/")
	req, err := http.NewRequest(http.MethodGet, base+"/loki/api/v1/labels", nil)
	if err != nil {
		return nil, &QueryError{"Loki 地址不合法"}
	}
	switch h := ds.Extra["headers"].(type) {
	case map[string]string:
		for k, v := range h {
			req.Header.Set(k, v)
		}
	case map[string]any:
		for k, v := range h {
			req.Header.Set(k, fmt.Sprint(v))
		}
	}
	req.Header.Set("Accept", "application/json")
	switch ds.AuthType {
	case "basic":
		req.SetBasicAuth(ds.Username, secret)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+secret)
	case "none", "":
	default:
		return nil, &QueryError{"不支持的 Loki 认证方式"}
	}
	return &LokiClient{baseURL: base + "/loki/api/v1", http: client, headers: req.Header}, nil
}

func lokiFailure(code int) error {
	switch code {
	case 400:
		return &QueryError{"Loki 拒绝查询，请检查标签选择器、关键词或时间范围"}
	case 401:
		return &UpstreamError{Message: "Loki 认证失败，请检查凭据"}
	case 403:
		return &UpstreamError{Message: "没有读取该 Loki 日志的权限，请检查租户请求头或账号权限"}
	case 404:
		return &UpstreamError{Message: "未找到 Loki API，请核对数据源地址是否正确"}
	case 429:
		return &UpstreamError{Message: "Loki 请求受限，请稍后重试或缩小时间范围"}
	case 408, 504:
		return &UpstreamError{Message: "Loki 查询超时，请缩小时间范围或增加标签筛选"}
	default:
		return &UpstreamError{Message: fmt.Sprintf("Loki 返回 HTTP %d，请检查数据源地址和上游服务", code)}
	}
}

type lokiEnvelope struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
}

func (c *LokiClient) getRaw(ctx context.Context, path string, params url.Values) (json.RawMessage, error) {
	endpoint := c.baseURL + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &QueryError{"Loki 地址不合法"}
	}
	req.Header = c.headers.Clone()
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, lokiFailure(408)
		}
		return nil, &UpstreamError{Message: "无法连接 Loki，请检查地址、网络和 TLS 设置"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, lokiFailure(res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxLokiResponseBytes+1))
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, lokiFailure(408)
		}
		return nil, &UpstreamError{Message: "读取 Loki 响应失败，请检查地址和网络"}
	}
	if len(raw) > maxLokiResponseBytes {
		return nil, &UpstreamError{Message: "Loki 响应超过 16 MiB，请缩小时间范围或减小每页条数"}
	}
	var env lokiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &UpstreamError{Message: "Loki 响应格式不正确，请检查地址和上游服务"}
	}
	if env.Status == "" {
		return nil, &UpstreamError{Message: "Loki 响应格式不正确，请检查地址和上游服务"}
	}
	if env.Status != "success" {
		return nil, &QueryError{"Loki 查询失败，请检查标签选择器、关键词和时间范围"}
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, &UpstreamError{Message: "Loki 响应缺少 data 字段，请检查上游服务"}
	}
	return env.Data, nil
}

func decodeLokiStrings(raw json.RawMessage) ([]string, error) {
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		if list == nil {
			list = []string{}
		}
		return list, nil
	}
	var wrapped struct {
		Values []string `json:"values"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, &UpstreamError{Message: "Loki 响应格式不正确，请检查地址和上游服务"}
	}
	if wrapped.Values == nil {
		wrapped.Values = []string{}
	}
	return wrapped.Values, nil
}

func (c *LokiClient) Test(ctx context.Context) (map[string]any, error) {
	end := time.Now().UnixMilli()
	params := url.Values{}
	params.Set("start", strconv.FormatInt((end-3600000)*1e6, 10))
	params.Set("end", strconv.FormatInt(end*1e6, 10))
	raw, err := c.getRaw(ctx, "/labels", params)
	if err != nil {
		return nil, err
	}
	labels, err := decodeLokiStrings(raw)
	if err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("Loki 查询成功（最近 1 小时发现 %d 个标签）", len(labels))
	if len(labels) == 0 {
		msg += "，请核对时间范围或租户请求头"
	}
	return map[string]any{"ok": true, "type": "loki", "message": msg, "labelCount": len(labels)}, nil
}

func (c *LokiClient) Labels(ctx context.Context) ([]string, error) {
	raw, err := c.getRaw(ctx, "/labels", nil)
	if err != nil {
		return nil, err
	}
	labels, err := decodeLokiStrings(raw)
	if err != nil {
		return nil, err
	}
	sort.Strings(labels)
	if len(labels) > 1000 {
		labels = labels[:1000]
	}
	return labels, nil
}

func (c *LokiClient) LabelValues(ctx context.Context, name string) ([]string, error) {
	if !validLokiLabelName(name) {
		return nil, &QueryError{"标签名不合法"}
	}
	raw, err := c.getRaw(ctx, "/label/"+url.PathEscape(name)+"/values", nil)
	if err != nil {
		return nil, err
	}
	values, err := decodeLokiStrings(raw)
	if err != nil {
		return nil, err
	}
	if len(values) > 1000 {
		values = values[:1000]
	}
	return values, nil
}

// build 校验结构化查询并生成 LogQL；标签过滤转为 label matcher，关键词转为行过滤，不透传任何原始表达式或 URL。
func (q LokiSearchRequest) build() (string, error) {
	if q.Start < 0 || q.End <= q.Start || q.End > maxLokiTimestampMs || q.End-q.Start > maxLokiRangeMs {
		return "", &QueryError{"请指定有效的时间范围，最长 7 天"}
	}
	if q.Size == 0 {
		q.Size = defaultLokiPageSize
	}
	if q.Size < 1 || q.Size > maxLokiPageSize || q.Offset < 0 || q.Offset+q.Size > maxLokiWindow {
		return "", &QueryError{"每页最多 200 条，仅支持前 1000 条，请缩小时间范围或增加过滤条件"}
	}
	if q.Order == "" {
		q.Order = "desc"
	}
	if q.Order != "asc" && q.Order != "desc" {
		return "", &QueryError{"无效的时间排序"}
	}
	if q.Mode == "" {
		q.Mode = "phrase"
	}
	if q.Mode != "phrase" && q.Mode != "all" && q.Mode != "any" {
		return "", &QueryError{"无效的关键词匹配方式"}
	}
	if utf8.RuneCountInString(q.Keyword) > maxLokiKeywordRunes || len(q.Filters) > maxLokiFilters {
		return "", &QueryError{"关键词最多 256 个字符，最多 12 条标签过滤"}
	}
	matchers := make([]string, 0, len(q.Filters))
	for _, f := range q.Filters {
		label := strings.TrimSpace(f.Label)
		if !validLokiLabelName(label) {
			return "", &QueryError{"标签名不合法，需以字母或下划线开头，仅包含字母、数字和下划线，且不能使用 __ 开头的内部标签"}
		}
		value := f.Value
		if strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > maxLokiKeywordRunes || hasControlChars(value) {
			return "", &QueryError{"标签值不能为空、包含控制字符或超过 256 字符"}
		}
		op := "="
		if f.Exclude {
			op = "!="
		}
		matchers = append(matchers, label+op+strconv.Quote(value))
	}
	selector := defaultLokiJobMatcher
	if len(matchers) > 0 {
		selector = "{" + strings.Join(matchers, ", ") + "}"
	}
	expr := selector
	keyword := strings.TrimSpace(q.Keyword)
	if keyword != "" {
		switch q.Mode {
		case "phrase":
			expr += " |= " + strconv.Quote(keyword)
		case "all":
			for _, token := range strings.Fields(keyword) {
				expr += " |= " + strconv.Quote(token)
			}
		case "any":
			tokens := strings.Fields(keyword)
			if len(tokens) > 0 {
				parts := make([]string, len(tokens))
				for i, token := range tokens {
					parts[i] = regexp.QuoteMeta(token)
				}
				expr += " |~ " + strconv.Quote(strings.Join(parts, "|"))
			}
		}
	}
	return expr, nil
}

func lokiPairString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, true
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		return n.String(), true
	}
	return "", false
}

type lokiStreamSeries struct {
	Stream map[string]string   `json:"stream"`
	Values [][]json.RawMessage `json:"values"`
}

type lokiMetricSeries struct {
	Metric map[string]string   `json:"metric"`
	Values [][]json.RawMessage `json:"values"`
	Value  []json.RawMessage   `json:"value"`
}

type lokiData struct {
	ResultType string          `json:"resultType"`
	Result     json.RawMessage `json:"result"`
}

func decodeLokiData(raw json.RawMessage) (*lokiData, error) {
	var d lokiData
	if err := json.Unmarshal(raw, &d); err != nil || d.ResultType == "" || len(d.Result) == 0 {
		return nil, &UpstreamError{Message: "Loki 响应格式不正确，请检查地址和上游服务"}
	}
	return &d, nil
}

type lokiEntry struct {
	ns     int64
	stream map[string]string
	line   string
}

func streamKey(stream map[string]string) string {
	keys := make([]string, 0, len(stream))
	for k := range stream {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(stream[k])
	}
	return b.String()
}

func lokiLogID(ns int64, key, line string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.FormatInt(ns, 10)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(line))
	return strconv.FormatUint(h.Sum64(), 16)
}

func (c *LokiClient) queryLogs(ctx context.Context, expr string, q LokiSearchRequest, direction string, limit int) ([]lokiEntry, error) {
	params := url.Values{}
	params.Set("query", expr)
	params.Set("start", strconv.FormatInt(q.Start*1e6, 10))
	params.Set("end", strconv.FormatInt(q.End*1e6-1, 10))
	params.Set("limit", strconv.Itoa(limit))
	params.Set("direction", direction)
	raw, err := c.getRaw(ctx, "/query_range", params)
	if err != nil {
		return nil, err
	}
	data, err := decodeLokiData(raw)
	if err != nil {
		return nil, err
	}
	if data.ResultType != "streams" {
		return nil, &UpstreamError{Message: "Loki 日志响应类型不是 streams，请检查上游服务"}
	}
	var series []lokiStreamSeries
	if err := json.Unmarshal(data.Result, &series); err != nil {
		return nil, &UpstreamError{Message: "Loki 日志响应格式不正确"}
	}
	entries := make([]lokiEntry, 0)
	for _, s := range series {
		if s.Stream == nil {
			s.Stream = map[string]string{}
		}
		for _, pair := range s.Values {
			if len(pair) != 2 {
				return nil, &UpstreamError{Message: "Loki 日志条目格式不正确"}
			}
			tsRaw, ok := lokiPairString(pair[0])
			if !ok {
				return nil, &UpstreamError{Message: "Loki 日志时间戳格式不正确"}
			}
			var line string
			if err := json.Unmarshal(pair[1], &line); err != nil {
				return nil, &UpstreamError{Message: "Loki 日志内容格式不正确"}
			}
			ns, err := strconv.ParseInt(tsRaw, 10, 64)
			if err != nil || ns < 0 || ns/1e6 > maxLokiTimestampMs {
				return nil, &UpstreamError{Message: "Loki 日志时间戳无法解析"}
			}
			entries = append(entries, lokiEntry{ns: ns, stream: s.Stream, line: line})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].ns == entries[j].ns {
			return streamKey(entries[i].stream)+entries[i].line < streamKey(entries[j].stream)+entries[j].line
		}
		if direction == "forward" {
			return entries[i].ns < entries[j].ns
		}
		return entries[i].ns > entries[j].ns
	})
	return entries, nil
}

func (c *LokiClient) queryBuckets(ctx context.Context, expr string, q LokiSearchRequest, stepMs int64) ([]LokiBucket, error) {
	metricExpr := fmt.Sprintf("sum(count_over_time(%s [%ds]))", expr, stepMs/1000)
	params := url.Values{}
	params.Set("query", metricExpr)
	params.Set("start", strconv.FormatInt(q.Start*1e6, 10))
	params.Set("end", strconv.FormatInt(q.End*1e6-1, 10))
	params.Set("step", strconv.FormatInt(stepMs/1000, 10))
	raw, err := c.getRaw(ctx, "/query_range", params)
	if err != nil {
		return nil, err
	}
	data, err := decodeLokiData(raw)
	if err != nil {
		return nil, err
	}
	if data.ResultType != "matrix" {
		return nil, &UpstreamError{Message: "Loki 时间分布响应类型不是 matrix，请检查上游服务"}
	}
	var series []lokiMetricSeries
	if err := json.Unmarshal(data.Result, &series); err != nil {
		return nil, &UpstreamError{Message: "Loki 时间分布响应格式不正确"}
	}
	sums := map[int64]float64{}
	for _, s := range series {
		for _, pair := range s.Values {
			if len(pair) != 2 {
				return nil, &UpstreamError{Message: "Loki 时间分布条目格式不正确"}
			}
			tsRaw, ok := lokiPairString(pair[0])
			if !ok {
				return nil, &UpstreamError{Message: "Loki 时间分布时间戳格式不正确"}
			}
			valRaw, ok := lokiPairString(pair[1])
			if !ok {
				return nil, &UpstreamError{Message: "Loki 时间分布数值格式不正确"}
			}
			ts, err := strconv.ParseFloat(tsRaw, 64)
			if err != nil || math.IsNaN(ts) || math.IsInf(ts, 0) {
				return nil, &UpstreamError{Message: "Loki 时间分布时间戳无法解析"}
			}
			val, err := strconv.ParseFloat(valRaw, 64)
			if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
				return nil, &UpstreamError{Message: "Loki 时间分布数值无法解析"}
			}
			ms := int64(math.Round(ts * 1000))
			if ms < q.Start || ms > q.End {
				continue
			}
			sums[ms] += val
		}
	}
	out := make([]LokiBucket, 0, len(sums))
	for ts, count := range sums {
		out = append(out, LokiBucket{Time: ts, Count: int64(math.Round(count))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

func (c *LokiClient) queryTotal(ctx context.Context, expr string, q LokiSearchRequest) (int64, error) {
	rangeSec := int64(math.Ceil(float64(q.End-q.Start) / 1000))
	if rangeSec < 1 {
		rangeSec = 1
	}
	totalExpr := fmt.Sprintf("sum(count_over_time(%s [%ds]))", expr, rangeSec)
	params := url.Values{}
	params.Set("query", totalExpr)
	params.Set("time", strconv.FormatInt(q.End*1e6-1, 10))
	raw, err := c.getRaw(ctx, "/query", params)
	if err != nil {
		return 0, err
	}
	data, err := decodeLokiData(raw)
	if err != nil {
		return 0, err
	}
	if data.ResultType != "vector" {
		return 0, &UpstreamError{Message: "Loki 计数响应类型不是 vector，请检查上游服务"}
	}
	var series []lokiMetricSeries
	if err := json.Unmarshal(data.Result, &series); err != nil {
		return 0, &UpstreamError{Message: "Loki 计数响应格式不正确"}
	}
	var total float64
	for _, s := range series {
		if len(s.Value) != 2 {
			return 0, &UpstreamError{Message: "Loki 计数响应条目格式不正确"}
		}
		valRaw, ok := lokiPairString(s.Value[1])
		if !ok {
			return 0, &UpstreamError{Message: "Loki 计数值格式不正确"}
		}
		val, err := strconv.ParseFloat(valRaw, 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			return 0, &UpstreamError{Message: "Loki 计数值无法解析"}
		}
		total += val
	}
	return int64(math.Round(total)), nil
}

func (c *LokiClient) Search(ctx context.Context, q LokiSearchRequest) (*LokiSearchResult, error) {
	started := time.Now()
	expr, err := q.build()
	if err != nil {
		return nil, err
	}
	if q.Size == 0 {
		q.Size = defaultLokiPageSize
	}
	if q.Order == "" {
		q.Order = "desc"
	}
	step := histogramStep(q.End - q.Start)
	direction := "backward"
	if q.Order == "asc" {
		direction = "forward"
	}
	limit := q.Offset + q.Size

	var (
		entries []lokiEntry
		buckets []LokiBucket
		total   int64
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		entries, err = c.queryLogs(gctx, expr, q, direction, limit)
		return err
	})
	g.Go(func() error {
		var err error
		buckets, err = c.queryBuckets(gctx, expr, q, step)
		return err
	})
	g.Go(func() error {
		var err error
		total, err = c.queryTotal(gctx, expr, q)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	if buckets == nil {
		buckets = []LokiBucket{}
	}
	items := make([]LokiLog, 0, q.Size)
	if q.Offset < len(entries) {
		end := q.Offset + q.Size
		if end > len(entries) {
			end = len(entries)
		}
		for _, e := range entries[q.Offset:end] {
			key := streamKey(e.stream)
			items = append(items, LokiLog{
				ID: lokiLogID(e.ns, key, e.line), Stream: e.stream, Time: e.ns / 1e6, Line: e.line,
			})
		}
	}
	return &LokiSearchResult{
		Total: total, Relation: "eq", Took: time.Since(started).Milliseconds(), IntervalMs: step,
		Buckets: buckets, Items: items, Query: expr,
	}, nil
}
