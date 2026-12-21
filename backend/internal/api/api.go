package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"opshub/internal/alerts"
	"opshub/internal/ansible"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/jump"
	"opshub/internal/kube"
	"opshub/internal/store"
	"opshub/internal/topology"
)

type Server struct {
	cfg        *config.Config
	store      *store.Store
	box        *crypto.Box
	kube       *kube.Manager
	topology   *topology.Builder
	fwd        *alerts.Forwarder
	router     *gin.Engine
	Automation *ansible.Manager
	// jump 统一建立「经跳板机」的 TCP 通道，供 SSH 终端、SFTP 与 k8s apiserver 共用。
	jump    *jump.Connector
	auditCh chan *store.AuditLog
	// auditPending 已入队但尚未落库的审计事件数，用于优雅关闭时等待写完。
	auditPending atomic.Int64
}

func NewServer(cfg *config.Config, st *store.Store, box *crypto.Box, km *kube.Manager) *Server {
	s := &Server{cfg: cfg, store: st, box: box, kube: km, fwd: alerts.NewForwarder(st, box), auditCh: make(chan *store.AuditLog, 1024)}
	s.topology = topology.NewBuilder(st, box)
	// 拓扑节点关联的活跃告警要排除被静默的，与告警列表默认隐藏静默的口径一致。
	s.topology.Silences = s.fwd.LoadSilences
	s.jump = jump.NewConnector(st, box, cfg.AnsibleKnownHosts)
	if km != nil {
		// 集群的 apiserver 可能不可直连：把跳板通道注入 kube 客户端，
		// 这样 exec/attach、日志流、指标等所有访问都自动走隧道，无需各处改。
		km.Tunnel = s.clusterTunnel
	}
	s.Automation = ansible.NewManager(st, box, ansible.NewRunner(cfg.AnsiblePlaybook, cfg.AnsibleKnownHosts))
	if cfg.AnsibleWorkers > 0 {
		s.Automation.Workers = cfg.AnsibleWorkers
	}
	s.startAuditWriter()
	s.startAuditPruner()
	if st != nil {
		s.ensureAlertRetentionSetting()
		s.startAlertPruner()
	}
	s.router = s.buildRouter()
	return s
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) buildRouter() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	// 仅在显式配置 OPSHUB_TRUSTED_PROXIES 时信任 X-Forwarded-For，避免公网直连伪造客户端 IP。
	if err := r.SetTrustedProxies(s.cfg.TrustedProxies); err != nil {
		log.Printf("OPSHUB_TRUSTED_PROXIES 配置无效，已按不信任代理头处理: %v", err)
		_ = r.SetTrustedProxies(nil)
	}
	r.Use(gin.Recovery(), s.requestLog(), s.securityHeaders(), s.cors(), s.audit())

	r.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	r.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := s.store.Pool.Ping(ctx); err != nil {
			c.JSON(503, gin.H{"status": "db unavailable"})
			return
		}
		c.JSON(200, gin.H{"status": "ready"})
	})

	api := r.Group("/api/v1")

	// 免鉴权
	api.GET("/version", s.versionInfo)
	api.POST("/auth/login", s.login)
	api.POST("/alerts/webhook/:source", s.alertWebhook)

	protected := api.Group("")
	protected.Use(s.authRequired())
	{
		protected.GET("/auth/me", s.me)
		protected.POST("/auth/logout", s.logout)
		protected.POST("/auth/password", s.changePassword)
		protected.GET("/system/info", s.systemInfo)

		// 用户、角色与权限目录
		protected.GET("/permissions", s.perm("users:manage"), listPermissions)
		protected.GET("/users", s.perm("users:manage"), s.listUsers)
		protected.POST("/users", s.perm("users:manage"), s.createUser)
		protected.PATCH("/users/:id", s.perm("users:manage"), s.updateUser)
		protected.DELETE("/users/:id", s.perm("users:manage"), s.deleteUser)
		protected.GET("/roles", s.perm("users:manage"), s.listRoles)
		protected.POST("/roles", s.perm("users:manage"), s.createRole)
		protected.PUT("/roles/:id", s.perm("users:manage"), s.updateRole)
		protected.DELETE("/roles/:id", s.perm("users:manage"), s.deleteRole)

		// 系统设置：告警保留天数与立即清理
		protected.GET("/settings/alert-retention", s.perm("users:manage"), s.getAlertRetention)
		protected.PUT("/settings/alert-retention", s.perm("users:manage"), s.updateAlertRetention)
		protected.POST("/settings/alert-retention/prune", s.perm("users:manage"), s.pruneAlertsNow)

		// 审计日志
		protected.GET("/audit/logs", s.perm("audit:view"), s.listAuditLogs)
		protected.GET("/audit/summary", s.perm("audit:view"), s.auditSummary)
		protected.GET("/audit/export", s.perm("audit:view"), s.exportAuditLogs)

		protected.GET("/clusters", s.perm("clusters:view"), s.listClusters)
		protected.POST("/clusters", s.perm("clusters:manage"), s.createCluster)
		protected.GET("/clusters/:id", s.perm("clusters:view"), s.requireCluster(), s.getCluster)
		protected.PATCH("/clusters/:id", s.perm("clusters:manage"), s.requireCluster(), s.updateCluster)
		protected.DELETE("/clusters/:id", s.perm("clusters:manage"), s.requireCluster(), s.deleteCluster)
		protected.POST("/clusters/:id/check", s.perm("clusters:manage"), s.requireCluster(), s.checkCluster)

		s.registerK8s(protected)
		s.registerTopology(protected)
		s.registerAnsible(protected)
		s.registerSSH(protected)
		s.registerAlertRules(protected)
		s.registerAlertRouting(protected)

		protected.GET("/alerts", s.perm("alerts:view"), s.listAlerts)
		protected.GET("/alerts/stats", s.perm("alerts:view"), s.alertStats)
		protected.GET("/alerts/ingest-info", s.perm("alerts:view"), s.alertIngestInfo)
		protected.GET("/alerts/:id", s.perm("alerts:view"), s.getAlert)
		protected.GET("/alert-targets", s.perm("alerts:view"), s.listAlertTargets)
		protected.POST("/alert-targets", s.perm("alerts:manage"), s.createAlertTarget)
		protected.PUT("/alert-targets/:id", s.perm("alerts:manage"), s.updateAlertTarget)
		protected.DELETE("/alert-targets/:id", s.perm("alerts:manage"), s.deleteAlertTarget)
		protected.POST("/alert-targets/:id/test", s.perm("alerts:manage"), s.testAlertTarget)
		protected.GET("/alert-forward-logs", s.perm("alerts:view"), s.listForwardLogs)

		// 看板可查询指标，日志只对有数据查询权限的账号开放。
		protected.GET("/datasources", s.perm("datasources:view", "query:view", "dashboards:view"), s.listDataSources)
		protected.POST("/datasources", s.perm("datasources:manage"), s.createDataSource)
		protected.GET("/datasources/:id", s.perm("datasources:view", "query:view", "dashboards:view"), s.getDataSource)
		protected.PATCH("/datasources/:id", s.perm("datasources:manage"), s.updateDataSource)
		protected.DELETE("/datasources/:id", s.perm("datasources:manage"), s.deleteDataSource)
		protected.POST("/datasources/:id/test", s.perm("datasources:manage"), s.testDataSource)
		queryPerm := s.perm("query:view", "dashboards:view")
		protected.POST("/datasources/:id/prometheus/query", queryPerm, s.promInstantQuery)
		protected.POST("/datasources/:id/prometheus/query_range", queryPerm, s.promRangeQuery)
		protected.GET("/datasources/:id/prometheus/labels", queryPerm, s.promLabels)
		protected.GET("/datasources/:id/prometheus/labels/:name/values", queryPerm, s.promLabelValues)
		protected.GET("/datasources/:id/prometheus/metrics", queryPerm, s.promMetrics)
		protected.GET("/datasources/:id/prometheus/metadata", queryPerm, s.promMetadata)
		protected.POST("/datasources/:id/elasticsearch/search", s.perm("query:view"), s.esSearch)
		protected.POST("/datasources/:id/loki/search", s.perm("query:view"), s.lokiSearch)
		protected.GET("/datasources/:id/loki/labels", queryPerm, s.lokiLabels)
		protected.GET("/datasources/:id/loki/label/:name/values", queryPerm, s.lokiLabelValues)

		// 自研可视化大盘（兼容 Grafana dashboard JSON：导入 / 导出 / 渲染）
		protected.GET("/dashboards", s.perm("dashboards:view"), s.listDashboards)
		protected.POST("/dashboards/import", s.perm("dashboards:manage"), s.importDashboard)
		protected.GET("/dashboards/:id", s.perm("dashboards:view"), s.getDashboard)
		protected.PUT("/dashboards/:id", s.perm("dashboards:manage"), s.updateDashboard)
		protected.PATCH("/dashboards/:id", s.perm("dashboards:manage"), s.updateDashboard)
		protected.DELETE("/dashboards/:id", s.perm("dashboards:manage"), s.deleteDashboard)
		protected.GET("/dashboards/:id/export", s.perm("dashboards:view"), s.exportDashboard)

		protected.GET("/grafana", s.perm("dashboards:view"), s.listGrafana)
		protected.POST("/grafana", s.perm("dashboards:manage"), s.createGrafana)
		protected.GET("/grafana/:id", s.perm("dashboards:view"), s.getGrafana)
		protected.PATCH("/grafana/:id", s.perm("dashboards:manage"), s.updateGrafana)
		protected.DELETE("/grafana/:id", s.perm("dashboards:manage"), s.deleteGrafana)
		protected.POST("/grafana/:id/test", s.perm("dashboards:manage"), s.testGrafana)
		protected.GET("/grafana/:id/dashboards", s.perm("dashboards:view"), s.grafanaDashboards)
		protected.Any("/grafana/:id/proxy/*path", s.perm("dashboards:view"), s.grafanaProxy)
	}

	s.registerStatic(r)
	return r
}

func (s *Server) registerStatic(r *gin.Engine) {
	dir := s.cfg.StaticDir
	indexPath := filepath.Join(dir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		return // 开发模式：前端独立 dev server
	}
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			Fail(c, 404, "接口不存在")
			return
		}
		p := filepath.Join(dir, filepath.Clean(c.Request.URL.Path))
		if strings.HasPrefix(p, filepath.Clean(dir)) {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				// Vite 在 /assets 下使用带内容哈希的文件名，入口 HTML 始终重新验证。
				if strings.HasPrefix(c.Request.URL.Path, "/assets/") {
					c.Header("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					c.Header("Cache-Control", "no-cache")
				}
				c.File(p)
				return
			}
		}
		if strings.HasPrefix(c.Request.URL.Path, "/assets/") {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.File(indexPath)
	})
}

func (s *Server) securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "SAMEORIGIN")
		c.Header("Referrer-Policy", "same-origin")
		c.Next()
	}
}

func (s *Server) requestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		// WebSocket 升级不记录响应体，只记状态
		c.Next()
		uid := c.GetString("uid")
		log.Printf("%s %s %d %s %s", c.Request.Method, c.Request.URL.Path, c.Writer.Status(), time.Since(start).Truncate(time.Millisecond), uid)
	}
}

func (s *Server) cors() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && s.originAllowed(origin) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Credentials", "true")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Requested-With")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func (s *Server) originAllowed(origin string) bool {
	if len(s.cfg.CORSOrigins) == 0 {
		return strings.HasPrefix(origin, "http://localhost:") || strings.HasPrefix(origin, "http://127.0.0.1:")
	}
	for _, o := range s.cfg.CORSOrigins {
		if o == "*" || o == origin {
			return true
		}
	}
	return false
}

// ---------- response helpers ----------

func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "data": data})
}

func Fail(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"code": status, "message": msg})
}

func bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		Fail(c, 400, "请求体格式错误: "+err.Error())
		return false
	}
	return true
}

// failErr 把内部错误映射成合适的 HTTP 状态码，避免把 500 都糊成一种。
func failErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		Fail(c, 404, "资源不存在")
	case errors.Is(err, store.ErrConflict):
		Fail(c, 409, "配置已被修改，请刷新后重试")
	case errors.Is(err, kube.ErrBadRequest):
		Fail(c, 400, err.Error())
	case errors.Is(err, kube.ErrConflict):
		Fail(c, 409, err.Error())
	case apierrors.IsConflict(err):
		Fail(c, 409, "资源已被修改，请刷新后重试")
	case apierrors.IsAlreadyExists(err):
		Fail(c, 409, "资源已存在: "+err.Error())
	case apierrors.IsNotFound(err):
		Fail(c, 404, "Kubernetes 资源不存在: "+err.Error())
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		Fail(c, 403, "kubeconfig 权限不足: "+err.Error())
	case apierrors.IsBadRequest(err), apierrors.IsInvalid(err):
		Fail(c, 400, "Kubernetes 校验失败: "+err.Error())
	default:
		Fail(c, 502, "操作失败: "+err.Error())
	}
}
