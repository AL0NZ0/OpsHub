package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"

	"opshub/internal/alerts"
	"opshub/internal/store"
)

// alertWebhook 接收 alertmanager / nightingale / generic 告警并入库、转发。
// 可选保护：配置了 OPSHUB_WEBHOOK_TOKEN 时要求请求头 X-Webhook-Token 或 ?token= 匹配。
func (s *Server) alertWebhook(c *gin.Context) {
	source := strings.ToLower(c.Param("source"))
	if s.cfg.WebhookToken != "" {
		tok := s.webhookTokenOf(c)
		if tok != s.cfg.WebhookToken {
			// 这条错误会直接显示在调用方（夜莺/alertmanager）的推送结果里，
			// 因此把「缺哪个头」写清楚，避免只看到 401 无从下手。
			if tok == "" {
				Fail(c, http.StatusUnauthorized, "未携带 webhook token：请在回调地址的 Headers 里加 X-Webhook-Token")
			} else {
				Fail(c, http.StatusUnauthorized, "webhook token 不匹配")
			}
			return
		}
	}
	const maxBody = 5 << 20
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBody+1))
	if len(body) > maxBody {
		Fail(c, http.StatusRequestEntityTooLarge, "告警报文不能超过 5 MiB")
		return
	}
	if err != nil {
		Fail(c, 400, "读取请求体失败")
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		Fail(c, 400, "请求体为空")
		return
	}
	parsed, err := alerts.Parse(source, body)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	if len(parsed) == 0 {
		Fail(c, 400, "报文中没有可识别的告警")
		return
	}
	ids := make([]string, 0, len(parsed))
	for _, a := range parsed {
		saved, err := s.fwd.Accept(c.Request.Context(), a)
		if err != nil {
			Fail(c, 500, "保存告警或加入通知队列失败")
			return
		}
		ids = append(ids, saved.ID)
	}
	OK(c, gin.H{"received": len(parsed), "ids": ids})
}

// webhookTokenOf 从请求中取出 webhook token。
// 除约定的 X-Webhook-Token / ?token= 外，也接受 Authorization: Bearer 与 ?auth=，
// 方便夜莺这类回调面板里只能填 Basic Auth 或自定义头的场景。
func (s *Server) webhookTokenOf(c *gin.Context) string {
	if tok := strings.TrimSpace(c.GetHeader("X-Webhook-Token")); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(c.Query("token")); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(c.Query("auth")); tok != "" {
		return tok
	}
	if h := strings.TrimSpace(c.GetHeader("Authorization")); h != "" {
		if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
			return strings.TrimSpace(h[7:])
		}
	}
	return ""
}

func (s *Server) listAlerts(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset = max(0, offset)
	f := store.AlertFilter{
		Compact: c.Query("compact") == "1",
		Source:  c.Query("source"), Status: c.Query("status"), Severity: c.Query("severity"),
		Search: strings.TrimSpace(c.Query("search")), Limit: limit, Offset: offset,
	}
	// 默认隐藏已被静默的告警：静默的含义是「我知道这条，先别吵我」，
	// 让它们继续占着列表只会把真正需要处理的新告警挤到后面去。
	// showSilenced=1 时照常显示（带「已静默」标记），用于核对静默有没有命中预期。
	showSilenced := truthyQuery(c, "showSilenced")
	hideSilenced := !showSilenced && f.Status != "resolved"
	// 已恢复的告警永远不算被静默（恢复消息不受静默，见 SilenceSet.Suppressed），
	// 所以「选已恢复」时根本不该去算排除列表，否则一条都查不出来。
	if hideSilenced {
		ids, err := s.silencedAlertIDs(c.Request.Context())
		if err != nil {
			Fail(c, 500, "读取静默状态失败: "+err.Error())
			return
		}
		f.ExcludeIDs = ids
	}
	items, total, err := s.store.ListAlerts(c.Request.Context(), f)
	if err != nil {
		Fail(c, 500, "查询告警失败: "+err.Error())
		return
	}
	// 列表里带上静默标记，否则值班同学要逐条点开才能发现「这批早就被静默了」。
	views := s.withSilences(c.Request.Context(), items, false)
	hidden := 0
	if hideSilenced && len(f.ExcludeIDs) > 0 {
		// 隐藏数要按「当前筛选条件下」算：直接报 len(ids) 会把其他来源、
		// 其他级别、搜索词之外的静默也算进来，和用户眼里的列表对不上。
		// 去掉排除重算一次 total，两者之差才是这一屏被静掉的条数。
		all := f
		all.ExcludeIDs = nil
		if n, err := s.store.CountAlerts(c.Request.Context(), all); err == nil {
			hidden = n - total
		}
	}
	OK(c, gin.H{
		"items": views, "total": total, "limit": limit, "offset": offset,
		"hiddenSilenced": hidden, "showSilenced": showSilenced,
	})
}

func (s *Server) alertStats(c *gin.Context) {
	stats, err := s.store.AlertStats(c.Request.Context())
	if err != nil {
		Fail(c, 500, "统计告警失败: "+err.Error())
		return
	}
	OK(c, stats)
}

// silencedAlertIDs 算出当前被静默拦下的告警 id。
//
// 判定一律走 SilenceSet.Suppressed，与投递链路共用同一套 matcher，
// 这样列表里「被隐藏」和「真的不会发通知」永远是同一批告警。
// 若改在 SQL 里用 jsonb 重写一遍匹配，=~ 正则的语义会和 Go 侧分叉，
// 最难查的那种 bug 就是这么来的。
//
// 只查 firing 的轻量字段（见 SuppressibleAlerts），活跃告警是去重后的
// 有限集合，不像历史告警会随时间无限增长。
func (s *Server) silencedAlertIDs(ctx context.Context) ([]string, error) {
	set := s.fwd.LoadSilences(ctx)
	if len(set) == 0 {
		return nil, nil
	}
	alerts, err := s.store.SuppressibleAlerts(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(alerts))
	for _, a := range alerts {
		if set.Suppressed(a) != nil {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}

// truthyQuery 把 1/true/yes/on 都当成真，避免前端换个写法就失效。
func truthyQuery(c *gin.Context, key string) bool {
	switch strings.ToLower(strings.TrimSpace(c.Query(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// alertView 在告警本体上附加两个只读字段，序列化后与原来平铺一致，
// 老调用方仍然按 Alert 解析即可。放在接口层而不是 store.Alert 里，
// 是因为它们不进数据库、也不属于告警本身。
type alertView struct {
	*store.Alert
	Silence *alerts.ActiveSilence `json:"silence,omitempty"`
	// Hints 是「静默这条告警」时可预填的匹配条件，前端不再自己拼标签。
	Hints []string `json:"silenceHints,omitempty"`
}

// withSilences 给一批告警补上静默标记。用同一次快照判断，
// 避免逐条读库导致同一屏里有的已静默有的没有。
// 判定用 Suppressed 而不是 Match：已恢复的告警照常发出恢复消息，
// 界面上再标「已静默」会和实际投递情况矛盾，排查时反而误导人。
func (s *Server) withSilences(ctx context.Context, list []*store.Alert, hints bool) []*alertView {
	set := s.fwd.LoadSilences(ctx)
	out := make([]*alertView, 0, len(list))
	for _, a := range list {
		v := &alertView{Alert: a}
		if hit := set.Suppressed(a); hit != nil {
			v.Silence = &alerts.ActiveSilence{
				ID: hit.ID, Comment: hit.Reason, EndsAt: hit.Expires,
				Permanent: !hit.Expires.Before(store.PermanentSilenceEnd.Add(-24 * time.Hour)),
			}
		}
		if hints {
			v.Hints = silenceCandidates(a)
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) getAlert(c *gin.Context) {
	a, err := s.store.GetAlert(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, s.withSilences(c.Request.Context(), []*store.Alert{a}, true)[0])
}

// 必须独立于持久化模型，避免通过列表、创建或编辑响应回显 Webhook 凭据。
type targetView struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	URL            string    `json:"url"`
	HasSecret      bool      `json:"hasSecret"`
	HasHeaders     bool      `json:"hasHeaders"`
	Enabled        bool      `json:"enabled"`
	FilterSource   string    `json:"filterSource"`
	FilterSeverity string    `json:"filterSeverity"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func describeTarget(t *store.AlertTarget, manage bool) targetView {
	label := "••••"
	if u, err := url.Parse(t.URL); manage && err == nil && u.Host != "" {
		label = u.Scheme + "://" + u.Host + "/••••"
	}
	return targetView{ID: t.ID, Name: t.Name, URL: label, HasSecret: t.Secret != "", HasHeaders: len(t.Headers) > 0,
		Enabled: t.Enabled, FilterSource: t.FilterSource, FilterSeverity: t.FilterSeverity, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

func (s *Server) listAlertTargets(c *gin.Context) {
	list, err := s.store.ListAlertTargets(c.Request.Context(), false)
	if err != nil {
		Fail(c, 500, "查询转发目标失败")
		return
	}
	manage := principalOf(c).Can("alerts:manage")
	out := make([]targetView, 0, len(list))
	for _, t := range list {
		out = append(out, describeTarget(t, manage))
	}
	OK(c, out)
}

type targetReq struct {
	Name           string            `json:"name"`
	URL            string            `json:"url"`
	Secret         *string           `json:"secret"`
	Headers        map[string]string `json:"headers"`
	Enabled        *bool             `json:"enabled"`
	FilterSource   string            `json:"filterSource"`
	FilterSeverity string            `json:"filterSeverity"`
	UpdatedAt      *time.Time        `json:"updatedAt"`
}

func (req targetReq) apply(c *gin.Context, t *store.AlertTarget) bool {
	if req.UpdatedAt != nil && !req.UpdatedAt.Equal(t.UpdatedAt) {
		failErr(c, store.ErrConflict)
		return false
	}
	t.Name = strings.TrimSpace(req.Name)
	if t.Name == "" {
		Fail(c, 400, "名称必填")
		return false
	}
	if raw := strings.TrimSpace(req.URL); raw != "" && raw != t.URL {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.Contains(raw, "••••") {
			Fail(c, 400, "请填写完整的 HTTP 或 HTTPS 推送地址")
			return false
		}
		if (t.Secret != "" && req.Secret == nil) || (len(t.Headers) > 0 && req.Headers == nil) {
			Fail(c, 400, "更换推送地址时，请重新填写或明确清除原签名密钥和请求头")
			return false
		}
		t.URL = raw
	}
	if t.URL == "" {
		Fail(c, 400, "推送地址必填")
		return false
	}
	if req.Secret != nil {
		t.Secret = *req.Secret
	}
	if req.Headers != nil {
		for k, v := range req.Headers {
			if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(v) || strings.EqualFold(k, "X-OpsHub-Signature") {
				Fail(c, 400, "请求头格式无效或覆盖了平台签名")
				return false
			}
		}
		t.Headers = req.Headers
	}
	if req.Enabled != nil {
		t.Enabled = *req.Enabled
	}
	t.FilterSource = strings.TrimSpace(req.FilterSource)
	t.FilterSeverity = strings.TrimSpace(req.FilterSeverity)
	return true
}

func (s *Server) createAlertTarget(c *gin.Context) {
	var req targetReq
	t := &store.AlertTarget{Enabled: true, Headers: map[string]string{}}
	if !bindJSON(c, &req) || !req.apply(c, t) {
		return
	}
	saved, err := s.store.CreateAlertTarget(c.Request.Context(), t)
	if err != nil {
		Fail(c, 500, "创建转发目标失败")
		return
	}
	OK(c, describeTarget(saved, true))
}

func (s *Server) updateAlertTarget(c *gin.Context) {
	var req targetReq
	if !bindJSON(c, &req) {
		return
	}
	t, err := s.store.GetAlertTarget(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	if !req.apply(c, t) {
		return
	}
	saved, err := s.store.UpdateAlertTarget(c.Request.Context(), t)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, describeTarget(saved, true))
}

func (s *Server) deleteAlertTarget(c *gin.Context) {
	if err := s.store.DeleteAlertTarget(c.Request.Context(), c.Param("id")); err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

func (s *Server) testAlertTarget(c *gin.Context) {
	t, err := s.store.GetAlertTarget(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	code, errMsg := s.fwd.SendTest(c.Request.Context(), t)
	if errMsg != "" {
		Fail(c, 502, "测试推送失败: "+errMsg)
		return
	}
	OK(c, gin.H{"ok": true, "httpStatus": code})
}

func (s *Server) listForwardLogs(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	logs, err := s.store.ListForwardLogs(c.Request.Context(), limit)
	if err != nil {
		Fail(c, 500, "查询转发日志失败: "+err.Error())
		return
	}
	OK(c, logs)
}
