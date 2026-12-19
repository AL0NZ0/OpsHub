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
