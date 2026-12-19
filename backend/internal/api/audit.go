package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/store"
)

// ---------- 写入（异步队列，避免拖慢业务请求） ----------

type auditMeta struct {
	action     string
	module     string
	targetType string
}

func moduleOf(action string) string {
	head := strings.SplitN(action, ".", 2)[0]
	switch head {
	case "users", "roles", "auth", "audit", "permission":
		return "system"
	case "grafana":
		return "dashboards"
	case "cluster":
		return "clusters"
	case "datasource":
		return "datasources"
	case "dashboard":
		return "dashboards"
	}
	return head
}

// deriveAction 根据 HTTP 方法与路由模板推导审计动作；返回空 action 表示不记录（普通读请求与高频查询）。
func deriveAction(method, full string) auditMeta {
	const prefix = "/api/v1"
	if !strings.HasPrefix(full, prefix) {
		return auditMeta{}
	}
	p := strings.TrimPrefix(full, prefix)
	if action, ok := strings.CutPrefix(p, "/ssh/:id/"); ok {
		return auditMeta{"ssh." + action, "ansible", "ansible_host"}
	}
	// 集群内 K8s 操作
	if strings.HasPrefix(p, "/clusters/:id/k8s/") {
		rel := strings.TrimPrefix(p, "/clusters/:id/k8s/")
		if strings.HasSuffix(rel, "/exec") {
			if method == http.MethodGet {
				return auditMeta{"k8s.pods.exec", "k8s", "pod"}
			}
			return auditMeta{}
		}
		// 读取 Secret 明文/原始 YAML 属于敏感操作，即使是 GET 也记录审计。
		if method == http.MethodGet {
			switch {
			case strings.HasPrefix(rel, "secrets/") && strings.HasSuffix(rel, "/data"):
				return auditMeta{"k8s.secrets.data.read", "k8s", "secret"}
			case strings.HasPrefix(rel, "secrets/") && strings.HasSuffix(rel, "/yaml"):
				return auditMeta{"k8s.secrets.yaml.read", "k8s", "secret"}
			}
			return auditMeta{}
		}
		segs := strings.Split(rel, "/")
		resource := segs[0]
		op := "create"
		last := segs[len(segs)-1]
		switch method {
		case http.MethodPut, http.MethodPatch:
			op = "update"
		case http.MethodDelete:
			op = "delete"
		case http.MethodPost:
			switch last {
			case "scale", "restart", "image", "cordon", "uncordon":
				op = last
			default:
				op = "create"
			}
		}
		if resource == "nodes" && last == "labels" && method == http.MethodPatch {
			op = "labels"
		}
		if last == "yaml" && op == "update" {
			op = "update"
		}
		if resource == "" {
			resource = "resource"
		}
		return auditMeta{"k8s." + resource + "." + op, "k8s", resource}
	}
	if method == http.MethodGet {
		return auditMeta{}
	}
	switch p {
	// 认证
	case "/auth/login":
		return auditMeta{"auth.login", "system", "session"}
	case "/auth/logout":
		return auditMeta{"auth.logout", "system", "session"}
	case "/auth/password":
		return auditMeta{"auth.change_password", "system", "user"}
	// 集群
	case "/clusters":
		if method == http.MethodPost {
			return auditMeta{"clusters.create", "clusters", "cluster"}
		}
	case "/clusters/:id":
		switch method {
		case http.MethodPatch, http.MethodPut:
			return auditMeta{"clusters.update", "clusters", "cluster"}
		case http.MethodDelete:
			return auditMeta{"clusters.delete", "clusters", "cluster"}
		}
	case "/clusters/:id/check":
		return auditMeta{"clusters.check", "clusters", "cluster"}
	// Ansible
	case "/ansible/jobs":
		if method == http.MethodPost {
			return auditMeta{"ansible.job.run", "ansible", "ansible_job"}
		}
	case "/ansible/jobs/:id/cancel":
		return auditMeta{"ansible.job.cancel", "ansible", "ansible_job"}
	case "/ansible/hosts":
		return auditMeta{"ansible.host.create", "ansible", "ansible_host"}
	case "/ansible/hosts/import":
		return auditMeta{"ansible.host.import", "ansible", "ansible_host"}
	case "/ansible/hosts/:id":
		return auditMeta{"ansible.host." + methodVerb(method), "ansible", "ansible_host"}
	case "/ansible/playbooks":
		return auditMeta{"ansible.playbook.create", "ansible", "ansible_playbook"}
	case "/ansible/playbooks/:id":
		return auditMeta{"ansible.playbook." + methodVerb(method), "ansible", "ansible_playbook"}
	case "/ansible/syntax":
		return auditMeta{"ansible.playbook.syntax", "ansible", "ansible_playbook"}
	case "/credentials":
		return auditMeta{"ansible.credential.create", "ansible", "credential"}
	case "/credentials/:id":
		return auditMeta{"ansible.credential." + methodVerb(method), "ansible", "credential"}
	// 告警
	case "/alert-routing":
		return auditMeta{"alerts.routing.update", "alerts", "alert_routing"}
	case "/alert-routing/test":
		return auditMeta{"alerts.routing.test", "alerts", "alert_routing"}
	case "/alert-rules", "/alert-rules/:id":
		return auditMeta{"alerts.rule." + methodVerb(method), "alerts", "alert_rule"}
	case "/alert-targets":
		return auditMeta{"alerts.target.create", "alerts", "alert_target"}
	case "/alert-targets/:id":
		return auditMeta{"alerts.target." + methodVerb(method), "alerts", "alert_target"}
	case "/alert-targets/:id/test":
		return auditMeta{"alerts.target.test", "alerts", "alert_target"}
	// 数据源
	case "/datasources":
		return auditMeta{"datasources.create", "datasources", "datasource"}
	case "/datasources/:id":
		return auditMeta{"datasources." + methodVerb(method), "datasources", "datasource"}
	case "/datasources/:id/test":
		return auditMeta{"datasources.test", "datasources", "datasource"}
	// 大盘
	case "/dashboards/import":
		return auditMeta{"dashboards.import", "dashboards", "dashboard"}
	case "/dashboards/:id":
		return auditMeta{"dashboards." + methodVerb(method), "dashboards", "dashboard"}
	// Grafana
	case "/grafana":
		return auditMeta{"grafana.create", "dashboards", "grafana"}
	case "/grafana/:id":
		return auditMeta{"grafana." + methodVerb(method), "dashboards", "grafana"}
	case "/grafana/:id/test":
		return auditMeta{"grafana.test", "dashboards", "grafana"}
	// 用户与角色
	case "/users":
		return auditMeta{"users.create", "system", "user"}
	case "/users/:id":
		return auditMeta{"users." + methodVerb(method), "system", "user"}
	case "/roles":
		return auditMeta{"roles.create", "system", "role"}
	case "/roles/:id":
		return auditMeta{"roles." + methodVerb(method), "system", "role"}
	// 系统设置
	case "/settings/alert-retention":
		return auditMeta{"settings.alert_retention." + methodVerb(method), "system", "setting"}
	case "/settings/alert-retention/prune":
		return auditMeta{"settings.alert_retention.prune", "system", "setting"}
	}
	return auditMeta{}
}

func methodVerb(method string) string {
	switch method {
	case http.MethodPost:
		return "create"
	case http.MethodPut, http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	}
	return strings.ToLower(method)
}

// audit 作为全局中间件，在请求结束后根据动作推导与显式标记写入审计。
func (s *Server) audit() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		s.recordAudit(c, time.Since(start))
	}
}

func (s *Server) recordAudit(c *gin.Context, dur time.Duration) {
	rawPath := c.Request.URL.Path
	if !strings.HasPrefix(rawPath, "/api/v1/") || strings.HasPrefix(rawPath, "/api/v1/alerts/webhook/") {
		return
	}
	full := c.FullPath()
	if full == "" {
		return
	}
	action := c.GetString("audit_action")
	module := c.GetString("audit_module")
	targetType := c.GetString("audit_target_type")
	if action == "" {
		meta := deriveAction(c.Request.Method, full)
		if meta.action == "" {
			return
		}
		action = meta.action
		if module == "" {
			module = meta.module
		}
		if targetType == "" {
			targetType = meta.targetType
		}
	}
	if module == "" {
		module = moduleOf(action)
	}
	status := c.Writer.Status()
	result := "success"
	if status == http.StatusForbidden {
		result = "denied"
	} else if status >= 400 {
		result = "failed"
	}
	if forced := c.GetString("audit_result"); forced != "" {
		result = forced
	}
	entry := &store.AuditLog{
		Action:     action,
		Module:     module,
		TargetType: targetType,
		TargetID:   c.Param("id"),
		TargetName: c.Param("name"),
		Method:     c.Request.Method,
		Path:       rawPath,
		StatusCode: status,
		Result:     result,
		IP:         c.ClientIP(),
		UserAgent:  c.Request.UserAgent(),
		DurationMs: int(dur.Milliseconds()),
		Detail:     map[string]any{},
	}
	if p := principalOf(c); p != nil {
		entry.ActorID = p.UserID
		entry.ActorName = p.Username
		entry.ActorRole = p.RoleName
	} else {
		entry.ActorID = c.GetString("audit_actor_id")
		entry.ActorName = c.GetString("audit_actor")
		entry.ActorRole = c.GetString("audit_actor_role")
	}
	if entry.ActorName == "" {
		entry.ActorName = "anonymous"
	}
	if v := c.GetString("audit_target_id"); v != "" {
		entry.TargetID = v
	}
	if v := c.GetString("audit_target_name"); v != "" {
		entry.TargetName = v
	}
	if v, ok := c.Get("audit_detail"); ok {
		if m, ok := v.(map[string]any); ok {
			for k, val := range m {
				entry.Detail[k] = val
			}
		}
	}
	if strings.Contains(full, "/k8s/") {
		rel := strings.TrimPrefix(full, "/api/v1/clusters/:id/k8s/")
		segs := strings.Split(rel, "/")
		if _, exists := entry.Detail["clusterId"]; !exists {
			entry.Detail["clusterId"] = c.Param("id")
		}
		entry.Detail["resource"] = segs[0]
		if ns := firstNonEmpty(c.Param("ns"), c.Query("namespace")); ns != "" {
			entry.Detail["namespace"] = ns
		}
		if entry.TargetName == "" {
			entry.TargetName = c.Param("name")
		}
	}
	if entry.TargetType == "cluster" && entry.TargetID == "" {
		entry.TargetID = c.Param("id")
	}
	select {
	case s.auditCh <- entry:
		s.auditPending.Add(1)
	default:
		log.Printf("审计队列已满，丢弃事件: %s", action)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) startAuditWriter() {
	go func() {
		for entry := range s.auditCh {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := s.store.InsertAudit(ctx, entry); err != nil {
				log.Printf("写入审计日志失败（%s）: %v", entry.Action, err)
			}
			cancel()
			s.auditPending.Add(-1)
		}
	}()
}

// FlushAudit 等待已入队的审计事件落库（优雅关闭时调用，最多等待 timeout）。
func (s *Server) FlushAudit(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.auditPending.Load() <= 0 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	log.Printf("等待审计日志落库超时，仍有 %d 条未写入", s.auditPending.Load())
}

// startAuditPruner 每隔 6 小时清理 180 天前的审计记录；多副本部署时通过 advisory lock 只让一个副本执行。
func (s *Server) startAuditPruner() {
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			release, ok, err := s.store.TryAdvisoryLock(ctx, store.LockAuditPruner)
			if err == nil && ok {
				if n, perr := s.store.PruneAudit(ctx, time.Now().AddDate(0, 0, -180)); perr != nil {
					log.Printf("清理过期审计日志失败: %v", perr)
				} else if n > 0 {
					log.Printf("已清理 %d 条过期审计日志", n)
				}
				release()
			}
			cancel()
		}
	}()
}

// ---------- 查询 API ----------

func parseAuditFilter(c *gin.Context) store.AuditFilter {
	f := store.AuditFilter{
		Actor:   strings.TrimSpace(c.Query("actor")),
		Module:  strings.TrimSpace(c.Query("module")),
		Result:  strings.TrimSpace(c.Query("result")),
		Action:  strings.TrimSpace(c.Query("action")),
		Keyword: strings.TrimSpace(c.Query("keyword")),
		From:    parseAuditTime(c.Query("from"), false),
		To:      parseAuditTime(c.Query("to"), true),
	}
	f.Page, _ = strconv.Atoi(c.Query("page"))
	if f.Page < 1 {
		f.Page = 1
	}
	f.PageSize, _ = strconv.Atoi(c.Query("pageSize"))
	if f.PageSize < 1 || f.PageSize > 200 {
		f.PageSize = 50
	}
	return f
}

func parseAuditTime(s string, endOfDay bool) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", s, time.Local); err == nil {
		return &t
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local); err == nil {
		return &t
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		if endOfDay {
			t = t.Add(24*time.Hour - time.Millisecond)
		}
		return &t
	}
	return nil
}

func (s *Server) listAuditLogs(c *gin.Context) {
	f := parseAuditFilter(c)
	items, total, err := s.store.ListAudit(c.Request.Context(), f)
	if err != nil {
		Fail(c, 500, "查询审计日志失败")
		return
	}
	OK(c, gin.H{"items": items, "total": total, "page": f.Page, "pageSize": f.PageSize})
}

func (s *Server) auditSummary(c *gin.Context) {
	sum, err := s.store.AuditSummary(c.Request.Context())
	if err != nil {
		Fail(c, 500, "统计审计日志失败")
		return
	}
	OK(c, sum)
}

func (s *Server) exportAuditLogs(c *gin.Context) {
	f := parseAuditFilter(c)
	f.Page = 1
	f.PageSize = 500
	ctx := c.Request.Context()
	items, _, err := s.store.ListAudit(ctx, f)
	if err != nil {
		Fail(c, 500, "导出审计日志失败")
		return
	}
	c.Set("audit_action", "audit.export")
	c.Set("audit_module", "system")
	c.Set("audit_target_type", "audit")
	c.Set("audit_detail", map[string]any{"filter": f.Keyword, "rows": len(items)})
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="opshub-audit-%s.csv"`, time.Now().Format("20060102-150405")))
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"时间", "操作人", "角色", "模块", "动作", "结果", "对象类型", "对象ID", "对象名称", "方法", "路径", "状态码", "IP", "耗时(ms)", "详情"})
	for _, a := range items {
		detail, _ := json.Marshal(a.Detail)
		_ = w.Write([]string{
			a.CreatedAt.Local().Format("2006-01-02 15:04:05"),
			a.ActorName, a.ActorRole, a.Module, a.Action, auditResultLabel(a.Result),
			a.TargetType, a.TargetID, a.TargetName, a.Method, a.Path,
			strconv.Itoa(a.StatusCode), a.IP, strconv.Itoa(a.DurationMs), string(detail),
		})
	}
	w.Flush()
}

func auditResultLabel(r string) string {
	switch r {
	case "success":
		return "成功"
	case "failed":
		return "失败"
	case "denied":
		return "拒绝"
	}
	return r
}
