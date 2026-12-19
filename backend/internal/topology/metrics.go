package topology

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"opshub/internal/datasource"
	"opshub/internal/store"
)

const metricQueryTimeout = 5 * time.Second

// nodeQueries 是手工节点最终要执行的 PromQL。Selector 走标准指标名自动生成，
// 任何一项 Expr 显式填写后覆盖对应的默认表达式。
//
// 标准约定（应用暴露 Prometheus 默认命名即可）：
//
//	http_requests_total{..., status="500"}
//	http_request_duration_seconds_bucket{...}
//	up
type nodeQueries struct {
	dsID                          string
	req, errRate, latency, health string
}

func queriesFor(m *store.TopologyMetric) nodeQueries {
	q := nodeQueries{dsID: m.DatasourceID}
	if sel := strings.TrimSpace(m.Selector); sel != "" {
		q.req = fmt.Sprintf(`sum(rate(http_requests_total{%s}[30s]))`, sel)
		q.errRate = fmt.Sprintf(`sum(rate(http_requests_total{%s,status=~"5.."}[30s]))`, sel)
		q.latency = fmt.Sprintf(`histogram_quantile(0.95, sum(rate(http_request_duration_seconds_bucket{%s}[30s])) by (le))`, sel)
		q.health = fmt.Sprintf(`max(up{%s})`, sel)
	}
	if v := strings.TrimSpace(m.RequestExpr); v != "" {
		q.req = v
	}
	if v := strings.TrimSpace(m.ErrorExpr); v != "" {
		q.errRate = v
	}
	if v := strings.TrimSpace(m.LatencyExpr); v != "" {
		q.latency = v
	}
	if v := strings.TrimSpace(m.HealthExpr); v != "" {
		q.health = v
	}
	return q
}

type queryValue struct {
	value   float64
	present bool // 查询成功且有数值
	ok      bool // 查询执行成功
	err     string
}

type metricValues struct {
	request, errorRate, latency, health         float64
	hasRequest, hasError, hasLatency, hasHealth bool // 该项是否已执行且可用于判定
}

type manualResult struct {
	status  string
	text    string
	reasons []string
	metrics []Metric
}

func evaluateManualNode(ctx context.Context, cli *datasource.PromClient, q nodeQueries, now time.Time) manualResult {
	aggregate := func(expr, mode string) queryValue {
		if expr == "" {
			return queryValue{ok: false}
		}
		qctx, cancel := context.WithTimeout(ctx, metricQueryTimeout)
		defer cancel()
		res, err := cli.InstantQuery(qctx, expr, now)
		if err != nil {
			msg := err.Error()
			if r := []rune(msg); len(r) > 160 {
				msg = string(r[:160]) + "…"
			}
			return queryValue{ok: false, err: msg}
		}
		vals := make([]float64, 0, len(res.Series))
		for _, s := range res.Series {
			if len(s.Points) == 0 {
				continue
			}
			p := s.Points[len(s.Points)-1]
			v, perr := strconv.ParseFloat(p.V, 64)
			if perr == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				vals = append(vals, v)
			}
		}
		if len(vals) == 0 {
			return queryValue{ok: true, present: false}
		}
		out := vals[0]
		for _, v := range vals[1:] {
			if mode == "max" {
				if v > out {
					out = v
				}
			} else {
				out += v
			}
		}
		return queryValue{ok: true, present: true, value: out}
	}

	rv := aggregate(q.req, "sum")
	ev := aggregate(q.errRate, "sum")
	lv := aggregate(q.latency, "max")
	hv := aggregate(q.health, "max")

	// 健康检查/请求量查询报错时优先暴露错误，避免把查询写错误显示成「无数据」
	for _, qv := range []queryValue{rv, ev, lv, hv} {
		if !qv.ok && qv.err != "" {
			return manualResult{status: StatusUnknown, text: "指标查询失败", reasons: []string{qv.err}}
		}
	}

	v := metricValues{}
	if rv.present {
		v.hasRequest, v.request = true, rv.value
	}
	if ev.ok {
		// 错误率查询成功但无序列，表示当前错误数为 0，而不是缺数据
		v.hasError, v.errorRate = true, ev.value
	}
	if lv.present {
		v.hasLatency, v.latency = true, lv.value
	}
	if hv.present {
		v.hasHealth, v.health = true, hv.value
	}
	return judgeMetrics(v)
}

// judgeMetrics 是纯函数：依据已取到的指标值决定节点状态与卡片上的数字。
// 规则固定且可解释：up=0 直接异常；错误率 >20% 异常、>5% 降级；其余有数据的节点视为正常。
func judgeMetrics(v metricValues) manualResult {
	res := manualResult{status: StatusOK, text: "运行正常"}
	// 只有「错误率查询成功但无错误」不算有信号：必须至少有请求量、延迟或健康检查之一
	if !v.hasRequest && !v.hasLatency && !v.hasHealth {
		return manualResult{status: StatusUnknown, text: "暂无指标数据"}
	}

	ratio := 0.0
	hasRatio := v.hasRequest && v.hasError && v.request > 0
	if hasRatio {
		ratio = v.errorRate / v.request
	}

	switch {
	case v.hasHealth && v.health < 1:
		res.status, res.text = StatusBad, "健康检查失败"
		res.reasons = append(res.reasons, fmt.Sprintf("健康检查 up = %s（低于 1）", trimFloat(v.health)))
	case hasRatio && ratio > 0.2:
		res.status, res.text = StatusBad, "错误率过高"
		res.reasons = append(res.reasons, fmt.Sprintf("错误率 %.1f%%，超过 20%% 阈值", ratio*100))
	case hasRatio && ratio > 0.05:
		res.status, res.text = StatusDegraded, "错误率偏高"
		res.reasons = append(res.reasons, fmt.Sprintf("错误率 %.1f%%，超过 5%% 阈值", ratio*100))
	case v.hasHealth && v.health >= 1 && !hasAnyRequestSignal(v):
		res.status, res.text = StatusOK, "健康检查正常"
	case v.hasRequest && v.request == 0 && v.hasHealth:
		res.status, res.text = StatusOK, "健康检查正常，暂无流量"
	case v.hasLatency && !v.hasRequest && !v.hasHealth:
		res.status, res.text = StatusOK, "延迟指标正常"
	}

	if v.hasRequest {
		res.metrics = append(res.metrics, Metric{Label: "请求量", Value: fmtRate(v.request)})
	}
	if v.hasRequest && v.hasError {
		if v.request > 0 {
			res.metrics = append(res.metrics, Metric{Label: "成功率", Value: fmt.Sprintf("%.1f%%", (1-ratio)*100)})
		} else {
			res.metrics = append(res.metrics, Metric{Label: "成功率", Value: "—"})
		}
	}
	if v.hasLatency {
		res.metrics = append(res.metrics, Metric{Label: "P95", Value: fmtLatency(v.latency)})
	}
	if v.hasHealth && !v.hasRequest {
		res.metrics = append(res.metrics, Metric{Label: "健康检查", Value: "up=" + trimFloat(v.health)})
	}
	// 指标都拿到了但没有显示项（例如只配了错误率查询且一直为 0）时补一条，卡片不至于空着
	if len(res.metrics) == 0 {
		res.metrics = append(res.metrics, Metric{Label: "指标", Value: "正常"})
	}
	return res
}

func hasAnyRequestSignal(v metricValues) bool {
	return v.hasRequest || v.hasLatency
}

func trimFloat(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e9 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func fmtRate(v float64) string {
	switch {
	case v >= 10000:
		return fmt.Sprintf("%.1f 万/s", v/10000)
	case v >= 1000:
		return fmt.Sprintf("%.1fk/s", v/1000)
	case v >= 100:
		return fmt.Sprintf("%.0f/s", v)
	case v >= 1:
		return fmt.Sprintf("%.1f/s", v)
	default:
		return fmt.Sprintf("%.2f/s", v)
	}
}

func fmtLatency(seconds float64) string {
	ms := seconds * 1000
	if ms >= 100 {
		return fmt.Sprintf("%.0f ms", ms)
	}
	if ms >= 1 {
		return fmt.Sprintf("%.1f ms", ms)
	}
	return fmt.Sprintf("%.2f ms", ms)
}

// evaluateManual 并发评估所有手工节点（并发度 4，节点数通常只有十几个）。
// 数据源按 ID 缓存复用；单个节点失败只影响自己，其它节点照常出结果。
func (b *Builder) evaluateManual(ctx context.Context, nodes []store.TopologyNode) map[string]manualResult {
	out := make(map[string]manualResult, len(nodes))
	type dsEntry struct {
		cli *datasource.PromClient
		err string
	}
	dsCache := map[string]dsEntry{}
	for _, n := range nodes {
		if n.Metric == nil {
			out[n.ID] = manualResult{status: StatusUnknown, text: "未绑定指标"}
			continue
		}
		id := n.Metric.DatasourceID
		if _, ok := dsCache[id]; ok {
			continue
		}
		ds, err := b.store.GetDataSource(ctx, id)
		if err != nil {
			dsCache[id] = dsEntry{err: "数据源不存在或已删除"}
			continue
		}
		if ds.Type != "prometheus" {
			dsCache[id] = dsEntry{err: "数据源类型不是 Prometheus 兼容接口"}
			continue
		}
		secret := b.dsSecret(ds)
		if ds.HasSecret && secret == "" {
			dsCache[id] = dsEntry{err: "数据源凭据无法解密，请重新配置"}
			continue
		}
		dsCache[id] = dsEntry{cli: datasource.NewPromClient(ds, secret)}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	now := b.now()
	for _, n := range nodes {
		if n.Metric == nil {
			continue
		}
		n := n
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			entry := dsCache[n.Metric.DatasourceID]
			var res manualResult
			if entry.cli == nil {
				res = manualResult{status: StatusUnknown, text: "未绑定可用数据源", reasons: []string{entry.err}}
			} else {
				res = evaluateManualNode(ctx, entry.cli, queriesFor(n.Metric), now)
			}
			mu.Lock()
			out[n.ID] = res
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
