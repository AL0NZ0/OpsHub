package api

import (
	"context"

	"github.com/gin-gonic/gin"

	"opshub/internal/kube"
)

// registerK8sExtras 挂载自定义资源（CRD）、通用 YAML 创建、巡检诊断与扩展资源列表。
func (s *Server) registerK8sExtras(g *gin.RouterGroup) {
	g.GET("/crds", s.k8sCRDs)
	g.GET("/custom/:group/:version/:plural", s.k8sCustomList)
	g.GET("/custom/:group/:version/:plural/:name/yaml", s.k8sCustomGetYAML)
	g.PUT("/custom/:group/:version/:plural/:name/yaml", s.k8sCustomPutYAML)
	g.DELETE("/custom/:group/:version/:plural/:name", s.k8sCustomDelete)
	g.POST("/resources", s.k8sCreateResource)
	g.GET("/diagnose", s.k8sDiagnose)

	g.GET("/replicasets", s.k8sListNamespaced(kube.ReplicaSets))
	g.GET("/hpas", s.k8sListNamespaced(kube.HPAs))
	g.GET("/networkpolicies", s.k8sListNamespaced(kube.NetworkPolicies))
	g.GET("/serviceaccounts", s.k8sListNamespaced(kube.ServiceAccounts))
	g.GET("/pvs", s.k8sListCluster(kube.PVs))
}

func (s *Server) k8sListNamespaced(fn func(ctx context.Context, kc *kube.Client, ns string) ([]map[string]any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		items, err := fn(c.Request.Context(), kc, nsQuery(c))
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, listResult(items, len(items)))
	}
}

func (s *Server) k8sListCluster(fn func(ctx context.Context, kc *kube.Client) ([]map[string]any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		items, err := fn(c.Request.Context(), kc)
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, listResult(items, len(items)))
	}
}

func (s *Server) k8sCRDs(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.ListCRDs(c.Request.Context(), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sCustomList(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.ListCustomResources(c.Request.Context(), kc, c.Param("group"), c.Param("version"), c.Param("plural"), nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sCustomGetYAML(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	text, err := kube.GetCustomYAML(c.Request.Context(), kc, c.Param("group"), c.Param("version"), c.Param("plural"), nsQuery(c), c.Param("name"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"yaml": text})
}

func (s *Server) k8sCustomPutYAML(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	var req struct {
		YAML string `json:"yaml" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}
	text, err := kube.ApplyCustomYAML(c.Request.Context(), kc, c.Param("group"), c.Param("version"), c.Param("plural"), nsQuery(c), c.Param("name"), req.YAML)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"yaml": text})
}

func (s *Server) k8sCustomDelete(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	if err := kube.DeleteCustomResource(c.Request.Context(), kc, c.Param("group"), c.Param("version"), c.Param("plural"), nsQuery(c), c.Param("name")); err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

func (s *Server) k8sCreateResource(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	var req struct {
		YAML string `json:"yaml" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}
	data, err := kube.CreateResourceYAML(c.Request.Context(), kc, req.YAML)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sDiagnose(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.DiagnoseNamespace(c.Request.Context(), kc, c.Query("namespace"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}
