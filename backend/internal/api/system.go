package api

import (
	"runtime"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/version"
)

func (s *Server) systemInfo(c *gin.Context) {
	OK(c, gin.H{
		"name": "OpsHub", "version": version.Version, "buildTime": version.BuildTime, "commit": version.Commit,
		"goVersion": runtime.Version(), "os": runtime.GOOS + "/" + runtime.GOARCH, "now": time.Now().UTC().Format(time.RFC3339),
	})
}

// alertIngestInfo 供「告警接入地址」弹窗展示：只说明是否需要 token，绝不下发 token 本身。
func (s *Server) alertIngestInfo(c *gin.Context) {
	base := "/api/v1/alerts/webhook"
	OK(c, gin.H{
		"basePath":      base,
		"tokenRequired": s.cfg.WebhookToken != "",
		"tokenHeader":   "X-Webhook-Token",
		"tokenQuery":    "token",
		"tokenBearer":   true,
		"sources":       []string{"alertmanager", "nightingale", "generic"},
	})
}
