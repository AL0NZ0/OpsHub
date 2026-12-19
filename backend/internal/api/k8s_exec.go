package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"opshub/internal/kube"
)

func (s *Server) wsCheckOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if strings.Contains(origin, "://"+r.Host) {
		return true
	}
	return s.originAllowed(origin)
}

// servePodExec 升级 WebSocket 并把连接交给 kube.ServeExec 桥接 SPDY。
func (s *Server) servePodExec(c *gin.Context, kc *kube.Client) {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     s.wsCheckOrigin,
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		// Upgrade 已写回 HTTP 错误
		return
	}
	container := c.Query("container")
	command := c.Query("command")
	if command == "" {
		command = "/bin/sh"
	}
	kube.ServeExec(c.Request.Context(), conn, kc, c.Param("ns"), c.Param("name"), container, command)
}
