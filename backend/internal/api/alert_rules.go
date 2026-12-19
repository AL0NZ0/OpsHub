package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/alerts"
	"opshub/internal/datasource"
	"opshub/internal/store"
)

func (s *Server) registerAlertRules(protected *gin.RouterGroup) {
	r := protected.Group("/alert-rules")
	r.GET("", s.perm("alerts:view"), s.listAlertRules)
	r.POST("/convert", s.perm("alerts:view"), s.convertAlertRules)
	// perm takes the union, so require both permissions with two independent guards.
	write := r.Group("", s.perm("alerts:manage"), s.perm("query:view"))
	write.POST("/preview", s.previewAlertRules)
	write.POST("", s.saveAlertRules)
	write.PUT("/:id", s.saveAlertRules)
	write.DELETE("/:id", s.deleteAlertRules)
	// 单条规则的启停独立于规则 YAML，所以走自己的子资源，不经过 PUT /:id 的
	// updatedAt 版本校验——否则关个开关会把用户正在编辑的规则打回冲突。
	write.PUT("/:id/rules/:group/:alert", s.setRuleSwitch)
}

func bindRuleJSON(c *gin.Context, dst any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	d.DisallowUnknownFields()
	err := d.Decode(dst)
	if err == nil {
		if d.Decode(new(any)) == io.EOF {
			return true
		}
	}
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		Fail(c, 413, "规则请求不能超过 1 MiB")
	} else {
		Fail(c, 400, "规则请求格式有误，请检查字段名、表达式和标签类型")
	}
	return false
}

func (s *Server) listAlertRules(c *gin.Context) {
	list, err := s.store.ListAlertRuleFiles(c.Request.Context())
	if err != nil {
		Fail(c, 500, "读取告警规则失败")
		return
	}
	OK(c, list)
}

func (s *Server) convertAlertRules(c *gin.Context) {
	var req struct {
		YAML   *string                `json:"yaml"`
		Groups []store.AlertRuleGroup `json:"groups"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	doc := alerts.RuleDocument{Groups: req.Groups}
	if req.YAML != nil {
		if req.Groups != nil {
			Fail(c, 400, "YAML 和图形化规则请每次只提交一种")
			return
		}
		parsed, err := alerts.ParseRuleYAML(*req.YAML)
		if err != nil {
			Fail(c, 400, err.Error())
			return
		}
		doc = parsed
	}
	if err := doc.Validate(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	data, err := doc.YAML()
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	OK(c, gin.H{"yaml": data, "groups": doc.Groups})
}

func (s *Server) ruleDatasource(c *gin.Context, id string) *store.DataSource {
	ds, err := s.store.GetDataSource(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		Fail(c, 400, "请选择有效的 Prometheus 数据源")
		return nil
	}
	if err != nil {
		Fail(c, 500, "读取数据源失败")
		return nil
	}
	if ds.Type != "prometheus" {
		Fail(c, 400, "告警规则仅支持 Prometheus 数据源")
		return nil
	}
	return ds
}

func (s *Server) saveAlertRules(c *gin.Context) {
	var req struct {
		Name         string                 `json:"name"`
		DatasourceID string                 `json:"datasourceId"`
		Enabled      bool                   `json:"enabled"`
		Groups       []store.AlertRuleGroup `json:"groups"`
		UpdatedAt    time.Time              `json:"updatedAt"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 200 || strings.ContainsAny(req.Name, "\r\n\x00") {
		Fail(c, 400, "请填写 1–200 字节的规则文件名称")
		return
	}
	doc := alerts.RuleDocument{Groups: req.Groups}
	if err := doc.Validate(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	// Every persisted rule must also be exportable within the import limit.
	if _, err := doc.YAML(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	ds := s.ruleDatasource(c, req.DatasourceID)
	if ds == nil {
		return
	}
	f, err := s.store.SaveAlertRuleFile(c.Request.Context(), c.Param("id"), &store.AlertRuleFile{
		Name: req.Name, DatasourceID: ds.ID, Enabled: req.Enabled, Groups: doc.Groups, UpdatedAt: req.UpdatedAt,
	})
	if err != nil {
		var pg *pgconn.PgError
		switch {
		case errors.Is(err, store.ErrRuleConflict), errors.Is(err, store.ErrNotFound):
			ruleWriteError(c, err)
		case errors.As(err, &pg) && pg.Code == "23505":
			Fail(c, 409, "规则文件名称已存在")
		case errors.As(err, &pg) && pg.Code == "23503":
			Fail(c, 409, "数据源已删除，请刷新后重新选择")
		default:
			Fail(c, 500, "保存告警规则失败")
		}
		return
	}
	c.Set("audit_target_id", f.ID)
	c.Set("audit_target_name", f.Name)
	c.Set("audit_detail", map[string]any{"enabled": f.Enabled, "datasourceId": f.DatasourceID, "groups": len(f.Groups)})
	OK(c, f)
}

func ruleWriteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		Fail(c, 404, "规则文件不存在")
	case errors.Is(err, store.ErrRuleConflict):
		Fail(c, 409, err.Error())
	default:
		Fail(c, 500, "修改告警规则失败")
	}
}

func (s *Server) deleteAlertRules(c *gin.Context) {
	if _, err := s.store.SaveAlertRuleFile(c.Request.Context(), c.Param("id"), nil); err != nil {
		ruleWriteError(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

// plausibleRuleName 只做路径参数的基本形状检查；规则是否真的存在由 SQL 说了算。
// 两者都要拦住空字符和换行，它们会让日志与审计记录串行。
func plausibleRuleName(s string) bool {
	return s != "" && len(s) <= 200 && s == strings.TrimSpace(s) && !strings.ContainsAny(s, "\r\n\x00")
}

// setRuleSwitch 单独启停一条规则。不带 updatedAt：开关不属于规则内容，
// 与并发的规则编辑互不冲突。
func (s *Server) setRuleSwitch(c *gin.Context) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if req.Enabled == nil {
		Fail(c, 400, "请指定 enabled")
		return
	}
	// 规则名允许空格和 %，前端用 encodeURIComponent 编码，Gin 取 Param 时已经解码过一次，
	// 这里绝不能再 PathUnescape：名字含 % 时会被当成非法转义而报「告警名编码无效」，
	// 含 %20 的则会被二次解码成空格，跟数据库里的原值对不上。
	group := c.Param("group")
	alert := c.Param("alert")
	if !plausibleRuleName(group) || !plausibleRuleName(alert) {
		Fail(c, 400, "规则组名或告警名无效")
		return
	}
	f, err := s.store.SetRuleSwitch(c.Request.Context(), c.Param("id"), group, alert, *req.Enabled)
	if err != nil {
		ruleWriteError(c, err)
		return
	}
	c.Set("audit_target_id", f.ID)
	c.Set("audit_target_name", f.Name)
	c.Set("audit_detail", map[string]any{"group": group, "alert": alert, "enabled": *req.Enabled})
	OK(c, f)
}

type rulePreview struct {
	Group   string              `json:"group"`
	Alert   string              `json:"alert"`
	Error   string              `json:"error,omitempty"`
	Total   int                 `json:"total"`
	Samples []alerts.RuleSample `json:"samples"`
}

// Preview is deliberately separate from scheduled evaluation. It never advances for timers
// or writes to the event outbox and cannot starve the scheduler's query workers.
var rulePreviewSlots = make(chan struct{}, 2)

func (s *Server) previewAlertRules(c *gin.Context) {
	var req struct {
		DatasourceID string                 `json:"datasourceId"`
		Groups       []store.AlertRuleGroup `json:"groups"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	doc := alerts.RuleDocument{Groups: req.Groups}
	if err := doc.Validate(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	ds := s.ruleDatasource(c, req.DatasourceID)
	if ds == nil {
		return
	}
	select {
	case rulePreviewSlots <- struct{}{}:
		defer func() { <-rulePreviewSlots }()
	default:
		Fail(c, 429, "规则预览繁忙，请稍后重试")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	client, err := s.newRuleClient(ds)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	now := time.Now().UTC()
	var results []rulePreview
	for _, g := range doc.Groups {
		for _, r := range g.Rules {
			if ctx.Err() != nil {
				Fail(c, 504, "预览超时，请减少规则数后重试")
				return
			}
			out := rulePreview{Group: g.Name, Alert: r.Alert, Samples: []alerts.RuleSample{}}
			compiled, compileErr := alerts.CompileRule(store.RuleSpec{Rule: r, Labels: g.Labels, Interval: g.Interval})
			if compileErr != nil {
				Fail(c, 400, compileErr.Error())
				return
			}
			samples, problem := sampleRule(ctx, client, r.Expr, compiled, now)
			if problem != "" {
				out.Error = problem
			} else {
				out.Total = len(samples)
				out.Samples = append(out.Samples, samples[:min(5, len(samples))]...)
			}
			results = append(results, out)
		}
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"results": results})
}

func (s *Server) newRuleClient(ds *store.DataSource) (*datasource.PromClient, error) {
	if ds.Type != "prometheus" {
		return nil, errors.New("需要 Prometheus 数据源")
	}
	secret := s.dsSecret(ds)
	if ds.HasSecret && secret == "" {
		return nil, errors.New("数据源凭据无法解密，请重新配置")
	}
	return datasource.NewPromClient(ds, secret), nil
}

func sampleRule(ctx context.Context, client *datasource.PromClient, expr string, rule *alerts.CompiledRule, now time.Time) ([]alerts.RuleSample, string) {
	qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := client.InstantQuery(qctx, expr, now)
	if err != nil {
		var qe *datasource.QueryError
		if errors.As(err, &qe) {
			msg := []rune(strings.ReplaceAll(qe.Message, "\x00", ""))
			return nil, "PromQL 查询错误：" + string(msg[:min(len(msg), 300)])
		}
		if errors.Is(qctx.Err(), context.DeadlineExceeded) {
			return nil, "Prometheus 查询超时"
		}
		// Transport errors may contain source URLs or the upstream response body.
		return nil, "Prometheus 查询失败，请检查数据源连通性及认证信息"
	}
	samples, err := rule.Samples(result)
	if err != nil {
		return nil, err.Error()
	}
	return samples, ""
}
