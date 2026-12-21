package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"opshub/internal/kube"
	"opshub/internal/store"
)

func (s *Server) wsCheckOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	// 反代卸载 TLS 后后端请求可能为 HTTP，以浏览器声明的协议归一化默认端口。
	defaultPort := ":80"
	if u.Scheme == "https" {
		defaultPort = ":443"
	}
	if strings.EqualFold(strings.TrimSuffix(u.Host, defaultPort), strings.TrimSuffix(r.Host, defaultPort)) {
		return true
	}
	return s.originAllowed(origin)
}

// Pod exec 升级后不再通过 HTTP 鉴权中间件，续用连接时仍要校验角色和集群范围。
func (s *Server) podExecContext(parent context.Context, session store.Session, clusterID string, interval time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithDeadline(parent, session.ExpiresAt)
	go func() {
		tick := time.NewTicker(interval)
		defer tick.Stop()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				check, stop := context.WithTimeout(ctx, 5*time.Second)
				ua, err := s.store.GetSessionAccess(check, session)
				stop()
				if err != nil {
					return
				}
				p := buildPrincipal(ua)
				if !p.Can("k8s:exec") || !p.ClusterAllowed(clusterID) {
					return
				}
			}
		}
	}()
	return ctx, cancel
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
	ctx, cancel := s.podExecContext(c.Request.Context(), c.MustGet("session").(store.Session), c.Param("id"), terminalRecheckInterval)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	kube.ServeExec(ctx, conn, kc, c.Param("ns"), c.Param("name"), container, command)
}
