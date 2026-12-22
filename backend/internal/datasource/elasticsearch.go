package datasource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"opshub/internal/store"
)

var (
	// A single local index or alias pattern. Do not accept path, cross-cluster
	// selectors, index lists, or an unrestricted wildcard from a query.
	indexPatternRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.*-]{0,254}$`)
	logFieldRE     = regexp.MustCompile(`^[a-zA-Z0-9_@][a-zA-Z0-9_@.-]{0,127}$`)
)

func validField(f string) bool {
	return logFieldRE.MatchString(f) && !strings.Contains(f, "..") && !strings.HasSuffix(f, ".")
}

type ESOptions struct {
	IndexPattern string
	TimeField    string
	MessageField string
}

func ParseESOptions(extra map[string]any) (ESOptions, error) {
	opt := ESOptions{"dw_syslog_*", "@timestamp", "message"}
	for key, target := range map[string]*string{"indexPattern": &opt.IndexPattern, "timeField": &opt.TimeField, "messageField": &opt.MessageField} {
		if raw, present := extra[key]; present {
			value, ok := raw.(string)
			if !ok || strings.TrimSpace(value) == "" {
				return opt, &QueryError{"请填写索引模式、时间字段和日志字段"}
			}
			*target = strings.TrimSpace(value)
		}
	}
	if !indexPatternRE.MatchString(opt.IndexPattern) {
		return opt, &QueryError{"索引模式需以小写字母或数字开头，仅支持小写字母、数字、下划线、点、短横线和星号，最多 255 字符"}
	}
	if !validField(opt.TimeField) || !validField(opt.MessageField) {
		return opt, &QueryError{"时间字段或日志字段不合法"}
	}
	return opt, nil
}

type ESFilter struct {
	Field   string `json:"field"`
	Value   string `json:"value"`
	Exclude bool   `json:"exclude"`
}

type ESSearchRequest struct {
	Start   int64      `json:"start"`
	End     int64      `json:"end"`
	Keyword string     `json:"keyword"`
	Mode    string     `json:"mode"`
	// Field 为空时搜索数据源配置的消息字段；"*" 表示用 multi_match 搜索全部字段；其他值必须是合法字段名。
	Field   string     `json:"field"`
	Filters []ESFilter `json:"filters"`
	Size    int        `json:"size"`
	Offset  int        `json:"offset"`
	Order   string     `json:"order"`
}

type ESLog struct {
	Index  string         `json:"index"`
	ID     string         `json:"id"`
	Time   int64          `json:"time"`
	Source map[string]any `json:"source"`
}

type ESBucket struct {
	Time  int64 `json:"time"`
	Count int64 `json:"count"`
}

type ESSearchResult struct {
	Total      int64      `json:"total"`
	Relation   string     `json:"relation"`
	Took       int64      `json:"took"`
	IntervalMS int64      `json:"intervalMs"`
	Buckets    []ESBucket `json:"buckets"`
	Items      []ESLog    `json:"items"`
	Warnings   []string   `json:"warnings,omitempty"`
}

type ESClient struct {
	options  ESOptions
	endpoint string
	headers  http.Header
	http     *http.Client
}

func NewESClient(ds *store.DataSource, secret string) (*ESClient, error) {
	opts, err := ParseESOptions(ds.Extra)
	if err != nil {
		return nil, err
	}
	client := dataSourceHTTP(ds)
	// This is the only upstream endpoint used, including for the connectivity check.
	endpoint := strings.TrimRight(ds.URL, "/") + "/" + opts.IndexPattern + "/_search?allow_no_indices=false&ignore_unavailable=false"
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, &QueryError{"Elasticsearch 地址不合法"}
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
	req.Header.Set("Content-Type", "application/json")
	switch ds.AuthType {
	case "basic":
		req.SetBasicAuth(ds.Username, secret)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+secret)
	case "apikey":
		req.Header.Set("Authorization", "ApiKey "+secret)
	case "none", "":
	default:
		return nil, &QueryError{"不支持的 Elasticsearch 认证方式"}
	}
	return &ESClient{options: opts, endpoint: endpoint, headers: req.Header, http: client}, nil
}

func histogramStep(span int64) int64 {
	for _, step := range []int64{1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600} {
		if span <= step*1000*90 {
			return step * 1000
		}
	}
	return 21600000
}

type esObject = map[string]any

func (q ESSearchRequest) build(opt ESOptions) (esObject, int64, error) {
	if q.Start < 0 || q.End <= q.Start || q.End > 253402300800000 || q.End-q.Start > 7*86400000 {
		return nil, 0, &QueryError{"请指定有效的时间范围，最长 7 天"}
	}
	if q.Size == 0 {
		q.Size = 100
	}
	if q.Size < 1 || q.Size > 200 || q.Offset < 0 || q.Offset > 10000-q.Size {
		return nil, 0, &QueryError{"每页最多 200 条，仅支持前 10000 条，请缩小时间范围或增加过滤条件"}
	}
	if q.Order == "" {
		q.Order = "desc"
	}
	if q.Order != "asc" && q.Order != "desc" {
		return nil, 0, &QueryError{"无效的时间排序"}
	}
	if q.Mode != "" && q.Mode != "phrase" && q.Mode != "all" && q.Mode != "any" {
		return nil, 0, &QueryError{"无效的关键词匹配方式"}
	}
	if utf8.RuneCountInString(q.Keyword) > 256 || len(q.Filters) > 12 {
		return nil, 0, &QueryError{"关键词最多 256 个字符，最多 12 条字段过滤"}
	}
	searchField := strings.TrimSpace(q.Field)
	if searchField != "" && searchField != "*" && !validField(searchField) {
		return nil, 0, &QueryError{"搜索字段不合法，请选择索引中的字段或全部字段"}
	}
	filters := []esObject{{"range": esObject{opt.TimeField: esObject{"gte": q.Start, "lt": q.End, "format": "epoch_millis"}}}}
	if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
		if searchField == "*" {
			// 全部字段：multi_match 兼容数值/日期等非文本字段，避免类型解析报错。
			mm := esObject{"query": keyword, "fields": []string{"*"}, "lenient": true}
			switch q.Mode {
			case "all":
				mm["operator"] = "and"
			case "any":
				mm["operator"] = "or"
			default:
				mm["type"] = "phrase"
			}
			filters = append(filters, esObject{"multi_match": mm})
		} else {
			field := searchField
			if field == "" {
				field = opt.MessageField
			}
			if q.Mode == "all" || q.Mode == "any" {
				op := "and"
				if q.Mode == "any" {
					op = "or"
				}
				filters = append(filters, esObject{"match": esObject{field: esObject{"query": keyword, "operator": op}}})
			} else {
				filters = append(filters, esObject{"match_phrase": esObject{field: keyword}})
			}
		}
	}
	var negative []esObject
	for _, f := range q.Filters {
		if !validField(f.Field) || strings.TrimSpace(f.Value) == "" || utf8.RuneCountInString(f.Value) > 256 {
			return nil, 0, &QueryError{"过滤字段不合法或值为空、超过 256 字符"}
		}
		clause := esObject{"match_phrase": esObject{f.Field: f.Value}}
		if f.Exclude {
			negative = append(negative, clause)
		} else {
			filters = append(filters, clause)
		}
	}
	conditions := esObject{"filter": filters}
	if len(negative) > 0 {
		conditions["must_not"] = negative
	}
	step := histogramStep(q.End - q.Start)
	return esObject{
		"query": esObject{"bool": conditions},
		"size":  q.Size, "from": q.Offset, "track_total_hits": 10000,
		"sort": []esObject{{opt.TimeField: esObject{"order": q.Order, "format": "epoch_millis"}}},
		"aggs": esObject{"timeline": esObject{"date_histogram": esObject{
			"field": opt.TimeField, "fixed_interval": fmt.Sprintf("%ds", step/1000),
			"min_doc_count": 0, "extended_bounds": esObject{"min": q.Start, "max": q.End - 1},
		}}},
	}, step, nil
}

type esResponse struct {
	Took     int64 `json:"took"`
	TimedOut bool  `json:"timed_out"`
	Shards   struct {
		Failed     int `json:"failed"`
		Successful int `json:"successful"`
	} `json:"_shards"`
	Hits struct {
		Total struct {
			Value    int64  `json:"value"`
			Relation string `json:"relation"`
		} `json:"total"`
		Hits []struct {
			Index  string         `json:"_index"`
			ID     string         `json:"_id"`
			Source map[string]any `json:"_source"`
			Sort   []json.Number  `json:"sort"`
		} `json:"hits"`
	} `json:"hits"`
	Aggregations struct {
		Timeline struct {
			Buckets []struct {
				Key   int64 `json:"key"`
				Count int64 `json:"doc_count"`
			} `json:"buckets"`
		} `json:"timeline"`
	} `json:"aggregations"`
}

func esFailure(code int) error {
	switch code {
	case 400:
		return &QueryError{"Elasticsearch 拒绝查询，请核对时间字段的日期映射、过滤字段类型和分页范围"}
	case 401:
		return &UpstreamError{Message: "Elasticsearch 认证失败，请检查凭据"}
	case 403:
		return &UpstreamError{Message: "没有读取该 Elasticsearch 索引的权限"}
	case 404:
		return &UpstreamError{Message: "未匹配到索引，请核对索引模式和 Elasticsearch 地址"}
	case 429:
		return &UpstreamError{Message: "Elasticsearch 请求受限，请稍后重试或缩小时间范围"}
	case 408, 504:
		return &UpstreamError{Message: "Elasticsearch 查询超时，请缩小时间范围"}
	default:
		return &UpstreamError{Message: fmt.Sprintf("Elasticsearch 返回 HTTP %d，请检查数据源地址和上游服务", code)}
	}
}

func (c *ESClient) execute(ctx context.Context, body esObject) (*esResponse, error) {
	body["timeout"] = fmt.Sprintf("%dms", c.http.Timeout.Milliseconds())
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, &QueryError{"Elasticsearch 地址不合法"}
	}
	req.Header = c.headers.Clone()
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, esFailure(408)
		}
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		return nil, &UpstreamError{Message: "无法连接 Elasticsearch，请检查地址、网络和 TLS 设置"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, esFailure(res.StatusCode)
	}
	const maxBytes = 16 << 20
	reader := &io.LimitedReader{R: res.Body, N: maxBytes + 1}
	dec := json.NewDecoder(reader)
	dec.UseNumber()
	var reply esResponse
	err = dec.Decode(&reply)
	if err == nil && dec.Decode(new(any)) != io.EOF {
		err = errors.New("invalid response")
	}
	if reader.N == 0 {
		return nil, &UpstreamError{Message: "日志响应超过 16 MiB，请减小每页条数"}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, esFailure(408)
	}
	if errors.Is(err, context.Canceled) {
		return nil, context.Canceled
	}
	if err == nil && reply.TimedOut {
		return nil, esFailure(408)
	}
	if err != nil || (reply.Hits.Total.Relation != "eq" && reply.Hits.Total.Relation != "gte") || reply.Hits.Hits == nil {
		return nil, &UpstreamError{Message: "Elasticsearch 响应格式不正确，请检查地址和时间字段映射"}
	}
	if reply.Shards.Failed > 0 && reply.Shards.Successful == 0 {
		return nil, &UpstreamError{Message: "所有分片查询失败，请核对索引和字段映射"}
	}
	return &reply, nil
}

func (c *ESClient) Test(ctx context.Context) (map[string]any, error) {
	end := time.Now().UnixMilli()
	// Probe index read access and both configured fields without fetching log contents.
	body := esObject{
		"size": 0, "track_total_hits": 1,
		"query": esObject{"bool": esObject{"filter": []esObject{
			{"range": esObject{c.options.TimeField: esObject{"gte": end - 900000, "lt": end, "format": "epoch_millis"}}},
			{"exists": esObject{"field": c.options.MessageField}},
		}}},
	}
	reply, err := c.execute(ctx, body)
	if err != nil {
		return nil, err
	}
	if reply.Shards.Failed > 0 {
		return nil, &UpstreamError{Message: "部分分片读取失败，请检查索引和字段映射"}
	}
	msg := "索引查询成功"
	if reply.Hits.Total.Value == 0 {
		msg += "，最近 15 分钟无匹配记录，请核对时间字段和消息字段"
	}
	return map[string]any{"ok": true, "type": "elasticsearch", "indexPattern": c.options.IndexPattern, "message": msg}, nil
}

func (c *ESClient) Search(ctx context.Context, q ESSearchRequest) (*ESSearchResult, error) {
	body, step, err := q.build(c.options)
	if err != nil {
		return nil, err
	}
	reply, err := c.execute(ctx, body)
	if err != nil {
		return nil, err
	}
	out := &ESSearchResult{Took: reply.Took, Total: reply.Hits.Total.Value, Relation: reply.Hits.Total.Relation, IntervalMS: step, Items: []ESLog{}, Buckets: []ESBucket{}}
	if reply.Aggregations.Timeline.Buckets == nil {
		return nil, &UpstreamError{Message: "缺少日志时间分布，请核对时间字段的日期映射"}
	}
	if reply.Shards.Failed > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d 个分片读取失败，结果和统计可能不完整", reply.Shards.Failed))
	}
	for _, hit := range reply.Hits.Hits {
		if len(hit.Sort) == 0 || hit.Source == nil {
			return nil, &UpstreamError{Message: "日志缺少时间排序值或 _source，请核对索引配置"}
		}
		ts, err := strconv.ParseInt(hit.Sort[0].String(), 10, 64)
		if err != nil || ts < 0 || ts >= 253402300800000 {
			return nil, &UpstreamError{Message: "时间字段无法转换成毫秒时间戳"}
		}
		preserveLogIDs(hit.Source)
		out.Items = append(out.Items, ESLog{Index: hit.Index, ID: hit.ID, Time: ts, Source: hit.Source})
	}
	for _, bucket := range reply.Aggregations.Timeline.Buckets {
		out.Buckets = append(out.Buckets, ESBucket{Time: bucket.Key, Count: bucket.Count})
	}
	return out, nil
}

// JSON.parse rounds integers outside the JS safe range. Keep trace and event
// IDs searchable and copyable even in nested ECS documents.
func preserveLogIDs(v any) any {
	switch n := v.(type) {
	case map[string]any:
		for k, val := range n {
			n[k] = preserveLogIDs(val)
		}
	case []any:
		for i, val := range n {
			n[i] = preserveLogIDs(val)
		}
	case json.Number:
		if len(n) >= 16 && !strings.ContainsAny(string(n), ".eE") {
			if i, err := n.Int64(); err != nil || i > 1<<53-1 || i < -(1<<53-1) {
				return n.String()
			}
		}
	}
	return v
}
