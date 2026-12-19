package api

import (
	"errors"
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"

	"opshub/internal/kube"
	"opshub/internal/store"
	"opshub/internal/topology"
)

// registerTopology 挂载每集群一张的服务拓扑：读快照、读配置、保存配置。
// 权限沿用集群控制台：查看需 k8s:view，编辑拓扑需 k8s:operate，且受集群范围限制。
func (s *Server) registerTopology(protected *gin.RouterGroup) {
	g := protected.Group("/clusters/:id/topology")
	g.Use(s.topologyGuard())
	g.GET("", s.getTopology)
	g.PUT("", s.saveTopology)
	g.GET("/snapshot", s.topologySnapshot)
}

func (s *Server) topologyGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := principalOf(c)
		if p == nil {
			Fail(c, http.StatusUnauthorized, "未登录")
			return
		}
		if !p.ClusterAllowed(c.Param("id")) {
			s.denyCluster(c)
			return
		}
		if c.Request.Method == http.MethodGet {
			if !p.Can("k8s:view") {
				s.deny(c, "k8s:view")
				return
			}
		} else if !p.Can("k8s:operate") {
			s.deny(c, "k8s:operate")
			return
		}
		c.Next()
	}
}

type topologyDataSource struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
}

// getTopology 返回已保存的拓扑文档，以及编辑时需要的命名空间与 Prometheus 数据源列表。
// 集群暂时连不上时仍返回已保存的文档，只是命名空间列表为空。
func (s *Server) getTopology(c *gin.Context) {
	ctx := c.Request.Context()
	clusterID := c.Param("id")
	doc, err := s.store.GetTopology(ctx, clusterID)
	if err != nil {
		failErr(c, err)
		return
	}
	namespaces := []string{}
	if kc, kerr := s.kube.Get(ctx, clusterID); kerr == nil {
		if list, lerr := kube.ListNamespaces(ctx, kc); lerr == nil {
			for _, it := range list {
				if name, ok := it["name"].(string); ok && name != "" {
					namespaces = append(namespaces, name)
				}
			}
			sort.Strings(namespaces)
		}
	}
	datasources := []topologyDataSource{}
	if list, lerr := s.store.ListDataSources(ctx); lerr == nil {
		for _, ds := range list {
			if ds.Type == "prometheus" {
				datasources = append(datasources, topologyDataSource{ID: ds.ID, Name: ds.Name, IsDefault: ds.IsDefault})
			}
		}
	}
	canEdit := false
	if p := principalOf(c); p != nil {
		canEdit = p.Can("k8s:operate")
	}
	OK(c, gin.H{
		"definition":  doc,
		"namespaces":  namespaces,
		"dataSources": datasources,
		"canEdit":     canEdit,
	})
}

// saveTopology 整份保存拓扑文档；version 不匹配时返回 409，避免两个标签页互相覆盖。
func (s *Server) saveTopology(c *gin.Context) {
	ctx := c.Request.Context()
	clusterID := c.Param("id")
	var doc store.TopologyDoc
	if !bindJSON(c, &doc) {
		return
	}
	doc.UpdatedBy, doc.UpdatedAt = "", nil
	if err := topology.NormalizeDoc(&doc); err != nil {
		Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	actor := ""
	if p := principalOf(c); p != nil {
		actor = p.Username
	}
	saved, err := s.store.SaveTopology(ctx, clusterID, &doc, actor)
	if errors.Is(err, store.ErrConflict) {
		Fail(c, http.StatusConflict, "拓扑配置已被其他人修改，请刷新页面后重新编辑")
		return
	}
	if err != nil {
		Fail(c, http.StatusInternalServerError, "保存拓扑失败: "+err.Error())
		return
	}
	if s.topology != nil {
		s.topology.Invalidate(clusterID)
	}
	c.Set("audit_action", "k8s.topology.update")
	c.Set("audit_module", "k8s")
	c.Set("audit_target_type", "cluster")
	c.Set("audit_target_id", clusterID)
	c.Set("audit_detail", map[string]any{
		"nodes": len(saved.Nodes), "edges": len(saved.Edges), "namespaces": saved.Discovery.Namespaces, "version": saved.Version,
	})
	OK(c, saved)
}

func (s *Server) topologySnapshot(c *gin.Context) {
	if s.topology == nil {
		Fail(c, http.StatusServiceUnavailable, "拓扑服务未初始化")
		return
	}
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	snap, err := s.topology.Snapshot(c.Request.Context(), c.Param("id"), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	OK(c, snap)
}
