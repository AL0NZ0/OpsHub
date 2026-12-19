package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/kube"
)

func timeNow() time.Time { return time.Now() }

// registerK8s 挂载 /api/v1/clusters/:id/k8s 下所有只读与写操作。
// 注意：所有写操作都会直接打到真实集群，前端已做二次确认。
func (s *Server) registerK8s(protected *gin.RouterGroup) {
	g := protected.Group("/clusters/:id/k8s")
	g.Use(s.k8sGuard())

	g.GET("/overview", s.k8sOverview)
	g.GET("/namespaces", s.k8sNamespaces)

	g.GET("/nodes", s.k8sNodes)
	g.GET("/nodes/:name", s.k8sNodeDetail)
	g.PATCH("/nodes/:name/labels", s.k8sNodeLabels)
	g.POST("/nodes/:name/cordon", s.k8sNodeCordon(true))
	g.POST("/nodes/:name/uncordon", s.k8sNodeCordon(false))
	g.DELETE("/nodes/:name", s.k8sNodeDelete)

	g.GET("/deployments", s.k8sDeployments)
	g.GET("/deployments/:ns/:name", s.k8sDeploymentDetail)
	g.GET("/statefulsets", s.k8sStatefulSets)
	g.GET("/daemonsets", s.k8sDaemonSets)
	g.GET("/jobs", s.k8sJobs)
	g.GET("/cronjobs", s.k8sCronJobs)

	g.GET("/pods", s.k8sPods)
	g.GET("/pods/:ns/:name", s.k8sPodDetail)
	g.GET("/pods/:ns/:name/logs", s.k8sPodLogs)
	g.GET("/pods/:ns/:name/exec", s.k8sPodExec)

	g.GET("/services", s.k8sServices)
	g.GET("/ingresses", s.k8sIngresses)
	g.GET("/configmaps", s.k8sConfigMaps)
	g.GET("/secrets", s.k8sSecrets)
	g.GET("/pvcs", s.k8sPVCs)
	g.GET("/storageclasses", s.k8sStorageClasses)
	g.GET("/events", s.k8sEvents)
	g.GET("/metrics", s.k8sMetrics)

	// 通用 YAML / 操作：命名空间级资源
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets", "replicasets", "services", "ingresses", "networkpolicies", "configmaps", "secrets", "serviceaccounts", "jobs", "cronjobs", "pods", "pvcs", "hpas"} {
		s.registerNamespacedOps(g, kind)
	}
	// 集群级资源（命名空间/PV 只开放 YAML 查看与编辑，不开放删除）
	g.GET("/storageclasses/:name/yaml", s.k8sGetYAML("storageclasses", false))
	g.PUT("/storageclasses/:name/yaml", s.k8sPutYAML("storageclasses", false))
	g.GET("/pvs/:name/yaml", s.k8sGetYAML("pvs", false))
	g.PUT("/pvs/:name/yaml", s.k8sPutYAML("pvs", false))
	g.GET("/namespaces/:name/yaml", s.k8sGetYAML("namespaces", false))
	g.PUT("/namespaces/:name/yaml", s.k8sPutYAML("namespaces", false))
	g.GET("/crds/:name/yaml", s.k8sGetYAML("crds", false))

	// 自定义资源 / 通用 YAML 创建 / 巡检诊断 / 扩展资源列表
	s.registerK8sExtras(g)
}

func (s *Server) registerNamespacedOps(g *gin.RouterGroup, kind string) {
	k := kind
	g.GET("/"+k+"/:ns/:name/yaml", s.k8sGetYAML(k, true))
	g.PUT("/"+k+"/:ns/:name/yaml", s.k8sPutYAML(k, true))
	g.DELETE("/"+k+"/:ns/:name", s.k8sDelete(k))
	if k == "configmaps" || k == "secrets" {
		g.GET("/"+k+"/:ns/:name/data", s.k8sResourceData(k))
	}
	if k == "deployments" || k == "statefulsets" || k == "daemonsets" {
		g.POST("/"+k+"/:ns/:name/scale", s.k8sScale(k))
		g.POST("/"+k+"/:ns/:name/restart", s.k8sRestart(k))
		g.POST("/"+k+"/:ns/:name/image", s.k8sUpdateImage(k))
	}
}

// kubeClient 取集群客户端并统一处理错误；失败时已写响应。
func (s *Server) kubeClient(c *gin.Context) (*kube.Client, bool) {
	kc, err := s.kube.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return nil, false
	}
	return kc, true
}

func nsQuery(c *gin.Context) string { return strings.TrimSpace(c.Query("namespace")) }

// ---------- 只读 ----------

func (s *Server) k8sOverview(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.Overview(c.Request.Context(), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sNamespaces(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.ListNamespaces(c.Request.Context(), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sNodes(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.ListNodes(c.Request.Context(), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sNodeDetail(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.GetNodeDetail(c.Request.Context(), kc, c.Param("name"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sNodeCordon(schedulable bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		if err := kube.SetNodeSchedulable(c.Request.Context(), kc, c.Param("name"), schedulable); err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"ok": true})
	}
}

func (s *Server) k8sNodeDelete(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	if err := kube.DeleteNode(c.Request.Context(), kc, c.Param("name")); err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

// listResult 统一列表响应：{items, count}
func listResult(items any, n int) gin.H { return gin.H{"items": items, "count": n} }

func (s *Server) k8sDeployments(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Deployments(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sDeploymentDetail(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.DeploymentDetail(c.Request.Context(), kc, c.Param("ns"), c.Param("name"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sStatefulSets(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.StatefulSets(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sDaemonSets(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.DaemonSets(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sJobs(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Jobs(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sCronJobs(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.CronJobs(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sPods(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Pods(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sPodDetail(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	data, err := kube.PodDetail(c.Request.Context(), kc, c.Param("ns"), c.Param("name"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

func (s *Server) k8sServices(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Services(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sIngresses(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Ingresses(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sConfigMaps(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.ConfigMaps(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sSecrets(c *gin.Context) {
	// 列表仅返回元信息与 key 名，禁止缓存响应。
	c.Header("Cache-Control", "no-store")
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.Secrets(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sPVCs(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.PVCs(c.Request.Context(), kc, nsQuery(c))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sStorageClasses(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.StorageClasses(c.Request.Context(), kc)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sEvents(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	items, err := kube.EventsForObject(c.Request.Context(), kc, nsQuery(c), strings.TrimSpace(c.Query("type")), strings.TrimSpace(c.Query("objectUID")))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, listResult(items, len(items)))
}

func (s *Server) k8sMetrics(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	scope := c.Query("scope")
	if scope != "" && scope != "pods" && scope != "nodes" {
		Fail(c, 400, "scope 仅支持 pods 或 nodes")
		return
	}
	data, err := kube.WithMetrics(c.Request.Context(), kc, nsQuery(c), scope)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, data)
}

// ---------- YAML ----------

func (s *Server) k8sGetYAML(kind string, namespaced bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if kind == "secrets" {
			c.Header("Cache-Control", "no-store")
		}
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		ns := ""
		if namespaced {
			ns = c.Param("ns")
		}
		text, err := kube.GetYAML(c.Request.Context(), kc, kind, ns, c.Param("name"))
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"yaml": text})
	}
}

func (s *Server) k8sPutYAML(kind string, namespaced bool) gin.HandlerFunc {
	return func(c *gin.Context) {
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
		ns := ""
		if namespaced {
			ns = c.Param("ns")
		}
		text, err := kube.ApplyYAML(c.Request.Context(), kc, kind, ns, c.Param("name"), req.YAML)
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"yaml": text})
	}
}

// k8sResourceData 返回 ConfigMap / Secret 解码后的数据（Secret 的 base64 值已转为明文，按需在数据抽屉中展示）。
// 明文响应禁止浏览器/代理缓存；读取 Secret 的审计动作由 deriveAction 统一标记为 k8s.secrets.data.read。
func (s *Server) k8sResourceData(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		data, err := kube.GetResourceData(c.Request.Context(), kc, kind, c.Param("ns"), c.Param("name"))
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, data)
	}
}

func (s *Server) k8sDelete(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		if err := kube.DeleteResource(c.Request.Context(), kc, kind, c.Param("ns"), c.Param("name")); err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"ok": true})
	}
}

func (s *Server) k8sScale(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		var req struct {
			Replicas *int32 `json:"replicas" binding:"required"`
		}
		if !bindJSON(c, &req) {
			return
		}
		if *req.Replicas < 0 || *req.Replicas > 10000 {
			Fail(c, 400, "副本数超出合理范围")
			return
		}
		if err := kube.Scale(c.Request.Context(), kc, kind, c.Param("ns"), c.Param("name"), *req.Replicas); err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"ok": true})
	}
}

func (s *Server) k8sRestart(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		if err := kube.Restart(c.Request.Context(), kc, kind, c.Param("ns"), c.Param("name")); err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"ok": true})
	}
}

func (s *Server) k8sUpdateImage(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		kc, ok := s.kubeClient(c)
		if !ok {
			return
		}
		var req struct {
			Container string `json:"container" binding:"required"`
			Image     string `json:"image" binding:"required"`
		}
		if !bindJSON(c, &req) {
			return
		}
		if err := kube.UpdateImage(c.Request.Context(), kc, kind, c.Param("ns"), c.Param("name"), req.Container, req.Image); err != nil {
			failErr(c, err)
			return
		}
		OK(c, gin.H{"ok": true})
	}
}

// ---------- Pod 日志 / 终端 ----------

func (s *Server) k8sPodLogs(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	tail, _ := strconv.ParseInt(c.DefaultQuery("tail", "500"), 10, 64)
	opts := kube.LogOptions{
		Container:  c.Query("container"),
		Tail:       tail,
		Follow:     c.Query("follow") == "1" || c.Query("follow") == "true",
		Previous:   c.Query("previous") == "1" || c.Query("previous") == "true",
		Timestamps: c.Query("timestamps") == "1" || c.Query("timestamps") == "true",
	}
	stream, err := kube.PodLogs(c.Request.Context(), kc, c.Param("ns"), c.Param("name"), opts)
	if err != nil {
		if opts.Previous && strings.Contains(err.Error(), "previous terminated container") {
			Fail(c, 400, "该容器没有上一次的日志（可能尚未重启过，或旧容器日志已被回收）")
			return
		}
		failErr(c, err)
		return
	}
	defer stream.Close()
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	c.Status(200)
	buf := make([]byte, 8192)
	for {
		n, rerr := stream.Read(buf)
		if n > 0 {
			if _, werr := c.Writer.Write(buf[:n]); werr != nil {
				return
			}
			c.Writer.Flush()
		}
		if rerr != nil {
			return
		}
	}
}

func (s *Server) k8sPodExec(c *gin.Context) {
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	s.servePodExec(c, kc)
}

var _ = fmt.Sprintf

func (s *Server) k8sNodeLabels(c *gin.Context) {
	var change kube.NodeLabelChange
	if !bindJSON(c, &change) {
		return
	}
	kc, ok := s.kubeClient(c)
	if !ok {
		return
	}
	c.Set("audit_detail", map[string]any{"operation": change.Action, "labelKey": change.Key, "labelValue": change.Value})
	labels, err := kube.ChangeNodeLabel(c.Request.Context(), kc, c.Param("name"), change)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"labels": labels})
}
