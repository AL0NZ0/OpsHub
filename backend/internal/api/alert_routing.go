package api

import (
	"context"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"opshub/internal/alerts"
	"opshub/internal/store"
)

func (s *Server) StartAlerts(ctx context.Context) {
	go s.fwd.Run(ctx)
	go s.runAlertRules(ctx)
}

func (s *Server) registerAlertRouting(g *gin.RouterGroup) {
	r := g.Group("/alert-routing", s.perm("alerts:manage"))
	r.GET("", s.getPolicy)
	r.PUT("", s.savePolicy)
	r.POST("/preview", s.previewRouting)
	r.POST("/parse", s.parseRouting)
	r.POST("/export", s.exportRouting)
	r.POST("/test", s.testReceiver)
	// 静默与发送策略同属通知治理，注册在一起便于按功能找代码。
	s.registerAlertSilences(g)
	// Personal notifications are scoped to this account, including for users
	// who cannot browse the global list of alert events.
	g.GET("/alert-inbox", s.listInbox)
	g.GET("/alert-inbox/unread", s.unreadAlerts)
	g.POST("/alert-inbox/read", s.readInbox)
}

func policyResponse(c *gin.Context, p *alerts.Policy, users []store.AlertContactUser) {
	c.Header("Cache-Control", "no-store")
	public := p.Public()
	OK(c, gin.H{"version": public.Version, "enabled": public.Enabled, "config": public.Config, "users": users})
}
func (s *Server) getPolicy(c *gin.Context) {
	ctx := c.Request.Context()
	p, err := s.fwd.LoadPolicy(ctx)
	if err != nil {
		Fail(c, 500, "无法读取策略，请检查数据库及加密密钥")
		return
	}
	users, err := s.store.AlertContactUsers(ctx)
	if err != nil {
		Fail(c, 500, "无法读取联系人")
		return
	}
	policyResponse(c, p, users)
}
func (s *Server) savePolicy(c *gin.Context) {
	var req struct {
		Version *int64         `json:"version"`
		Enabled *bool          `json:"enabled"`
		Config  alerts.Routing `json:"config"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if req.Version == nil || req.Enabled == nil {
		Fail(c, 400, "缺少配置版本或启用状态")
		return
	}
	ctx := c.Request.Context()
	p, err := s.fwd.LoadPolicy(ctx)
	if err != nil {
		Fail(c, 500, "无法读取已保存策略")
		return
	}
	if *req.Version != p.Version {
		Fail(c, 409, alerts.ErrPolicyChanged.Error())
		return
	}
	if err = p.Resolve(&req.Config); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	users, err := s.store.AlertContactUsers(ctx)
	if err != nil {
		Fail(c, 500, "无法读取联系人")
		return
	}
	active := map[string]bool{}
	for _, u := range users {
		active[u.ID] = true
	}
	for _, r := range req.Config.Receivers {
		if r.UserID != "" && !active[r.UserID] {
			Fail(c, 400, r.Name+" 绑定的平台用户已禁用或不存在")
			return
		}
	}
	next := &alerts.Policy{Version: *req.Version, Enabled: *req.Enabled, Config: req.Config}
	saved, err := s.fwd.SavePolicy(ctx, next)
	if errors.Is(err, alerts.ErrPolicyChanged) {
		Fail(c, 409, err.Error())
		return
	}
	if err != nil {
		Fail(c, 500, "策略保存失败，原设置保持不变")
		return
	}
	c.Set("audit_detail", map[string]any{"version": saved.Version, "receivers": len(saved.Config.Receivers), "enabled": saved.Enabled})
	policyResponse(c, saved, users)
}
func (s *Server) parseRouting(c *gin.Context) {
	var req struct {
		YAML string `json:"yaml"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	cfg, err := alerts.ParseRouting(req.YAML)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, cfg)
}
func (s *Server) exportRouting(c *gin.Context) {
	var req struct {
		Config alerts.Routing `json:"config"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if err := req.Config.Validate(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	data, err := yaml.Marshal(req.Config)
	if err != nil {
		Fail(c, 400, "配置无法转换为 YAML")
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"yaml": string(data)})
}
func (s *Server) previewRouting(c *gin.Context) {
	var req struct {
		Config alerts.Routing    `json:"config"`
		Labels map[string]string `json:"labels"`
		Status string            `json:"status"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if req.Status != "firing" && req.Status != "resolved" {
		Fail(c, 400, "请选择 firing 或 resolved")
		return
	}
	if err := req.Config.Validate(); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	OK(c, req.Config.Preview(req.Labels, req.Status))
}
func (s *Server) testReceiver(c *gin.Context) {
	var req struct {
		Receiver string `json:"receiver"`
		Version  *int64 `json:"version"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if req.Version == nil {
		Fail(c, 400, "请选择已保存版本")
		return
	}
	recipients, err := s.fwd.TestReceiver(c.Request.Context(), req.Receiver, *req.Version)
	if errors.Is(err, alerts.ErrPolicyChanged) {
		Fail(c, 409, err.Error())
		return
	}
	if errors.Is(err, alerts.ErrNoRecipient) {
		Fail(c, 400, err.Error())
		return
	}
	if err != nil {
		Fail(c, 500, "测试消息入队失败")
		return
	}
	c.Set("audit_target_name", req.Receiver)
	OK(c, gin.H{"recipients": recipients})
}
func (s *Server) listInbox(c *gin.Context) {
	before, err := strconv.ParseInt(c.DefaultQuery("before", "0"), 10, 64)
	if err != nil || before < 0 {
		Fail(c, 400, "分页参数无效")
		return
	}
	items, err := s.store.ListInbox(c.Request.Context(), principalOf(c).UserID, before, c.Query("unread") == "1")
	if err != nil {
		Fail(c, 500, "读取通知失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"items": items[:min(20, len(items))], "hasMore": len(items) > 20})
}
func (s *Server) unreadAlerts(c *gin.Context) {
	n, err := s.store.UnreadAlerts(c.Request.Context(), principalOf(c).UserID)
	if err != nil {
		Fail(c, 500, "读取未读数量失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"count": n})
}
func (s *Server) readInbox(c *gin.Context) {
	var req struct {
		ID      int64 `json:"id"`
		Through bool  `json:"through"`
	}
	if !bindRuleJSON(c, &req) {
		return
	}
	if req.ID <= 0 {
		Fail(c, 400, "通知 ID 无效")
		return
	}
	if err := s.store.ReadInbox(c.Request.Context(), principalOf(c).UserID, req.ID, req.Through); err != nil {
		Fail(c, 500, "标记已读失败")
		return
	}
	OK(c, gin.H{"ok": true})
}
