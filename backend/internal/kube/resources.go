package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	sigsyaml "sigs.k8s.io/yaml"
)

// ResDef 描述一个可通过 YAML 读写/删除的资源类型。
type ResDef struct {
	Key        string
	GVR        schema.GroupVersionResource
	Namespaced bool
}

var ResDefs = map[string]ResDef{
	"deployments":     {"deployments", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, true},
	"statefulsets":    {"statefulsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, true},
	"daemonsets":      {"daemonsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, true},
	"replicasets":     {"replicasets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, true},
	"services":        {"services", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, true},
	"ingresses":       {"ingresses", schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, true},
	"networkpolicies": {"networkpolicies", schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, true},
	"configmaps":      {"configmaps", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, true},
	"secrets":         {"secrets", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, true},
	"serviceaccounts": {"serviceaccounts", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, true},
	"jobs":            {"jobs", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, true},
	"cronjobs":        {"cronjobs", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, true},
	"pods":            {"pods", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, true},
	"pvcs":            {"pvcs", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, true},
	"pvs":             {"pvs", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, false},
	"storageclasses":  {"storageclasses", schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, false},
	"namespaces":      {"namespaces", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, false},
	"hpas":            {"hpas", schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, true},
	"crds":            {"crds", schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, false},
}

var (
	ErrConflict   = errors.New("资源已被修改，请重新加载最新的 YAML")
	ErrBadRequest = errors.New("请求参数错误")
)

// gvrFor 处理老集群的 API 版本差异（如 CronJob 在 K8s < 1.21 只有 batch/v1beta1，
// HPA 在 K8s < 1.23 只有 autoscaling/v2beta2 与 v2beta1）。
// 注意：必须判断“该版本下是否真的有这个资源”，不能只看 GroupVersion 是否存在——
// 1.20 集群存在 batch/v1（只有 jobs），但没有 batch/v1 的 cronjobs。
func gvrFor(ctx context.Context, c *Client, def ResDef) schema.GroupVersionResource {
	switch def.Key {
	case "cronjobs":
		for _, ver := range []string{"v1", "v1beta1"} {
			if hasAPIResource(c, "batch/"+ver, "cronjobs") {
				return schema.GroupVersionResource{Group: "batch", Version: ver, Resource: "cronjobs"}
			}
		}
	case "hpas":
		for _, ver := range []string{"v2", "v2beta2", "v2beta1"} {
			if hasAPIResource(c, "autoscaling/"+ver, "horizontalpodautoscalers") {
				return schema.GroupVersionResource{Group: "autoscaling", Version: ver, Resource: "horizontalpodautoscalers"}
			}
		}
	}
	return def.GVR
}

func hasAPIResource(c *Client, groupVersion, resource string) bool {
	list, err := c.Typed.Discovery().ServerResourcesForGroupVersion(groupVersion)
	if err != nil || list == nil {
		return false
	}
	for _, r := range list.APIResources {
		if r.Name == resource {
			return true
		}
	}
	return false
}

// ---------- 通用 unstructured YAML 读写（也供自定义资源复用） ----------

func getUnstructuredYAML(ctx context.Context, c *Client, gvr schema.GroupVersionResource, namespaced bool, ns, name string) (string, error) {
	var (
		obj *unstructured.Unstructured
		err error
	)
	if namespaced {
		obj, err = c.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	} else {
		obj, err = c.Dynamic.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return "", err
	}
	return marshalUnstructured(obj)
}

func marshalUnstructured(obj *unstructured.Unstructured) (string, error) {
	cp := obj.DeepCopy()
	unstructured.RemoveNestedField(cp.Object, "metadata", "managedFields")
	b, err := sigsyaml.Marshal(cp.Object)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// applyUnstructuredYAML 校验路径一致性 + resourceVersion 乐观锁后更新，返回最新 YAML。
func applyUnstructuredYAML(ctx context.Context, c *Client, gvr schema.GroupVersionResource, namespaced bool, ns, name, yamlStr string) (string, error) {
	if namespaced && ns == "" {
		return "", fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	if strings.TrimSpace(yamlStr) == "" {
		return "", fmt.Errorf("%w: YAML 为空", ErrBadRequest)
	}
	var m map[string]any
	if err := sigsyaml.Unmarshal([]byte(yamlStr), &m); err != nil {
		return "", fmt.Errorf("%w: YAML 解析失败: %v", ErrBadRequest, err)
	}
	// 强制路径一致性，防止改 metadata 误改别的资源
	meta, _ := m["metadata"].(map[string]any)
	if meta == nil {
		return "", fmt.Errorf("%w: YAML 缺少 metadata", ErrBadRequest)
	}
	if n, _ := meta["name"].(string); n != "" && n != name {
		return "", fmt.Errorf("%w: metadata.name (%s) 与路径 (%s) 不一致", ErrBadRequest, n, name)
	}
	meta["name"] = name
	if namespaced {
		if n, _ := meta["namespace"].(string); n != "" && n != ns {
			return "", fmt.Errorf("%w: metadata.namespace (%s) 与路径 (%s) 不一致", ErrBadRequest, n, ns)
		}
		meta["namespace"] = ns
	} else {
		delete(meta, "namespace")
	}
	delete(m, "status")

	var (
		live *unstructured.Unstructured
		err  error
	)
	if namespaced {
		live, err = c.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	} else {
		live, err = c.Dynamic.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return "", err
	}
	bodyRV, _ := meta["resourceVersion"].(string)
	if bodyRV != "" && bodyRV != live.GetResourceVersion() {
		return "", ErrConflict
	}
	meta["resourceVersion"] = live.GetResourceVersion()
	if v, _ := m["apiVersion"].(string); v == "" {
		m["apiVersion"] = live.GetAPIVersion()
	}
	if v, _ := m["kind"].(string); v == "" {
		m["kind"] = live.GetKind()
	}
	obj := &unstructured.Unstructured{Object: m}
	if namespaced {
		_, err = c.Dynamic.Resource(gvr).Namespace(ns).Update(ctx, obj, metav1.UpdateOptions{})
	} else {
		_, err = c.Dynamic.Resource(gvr).Update(ctx, obj, metav1.UpdateOptions{})
	}
	if err != nil {
		return "", err
	}
	return getUnstructuredYAML(ctx, c, gvr, namespaced, ns, name)
}

func GetYAML(ctx context.Context, c *Client, kind, ns, name string) (string, error) {
	def, ok := ResDefs[kind]
	if !ok {
		return "", fmt.Errorf("%w: 不支持的资源类型 %s", ErrBadRequest, kind)
	}
	if def.Namespaced && ns == "" {
		return "", fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	return getUnstructuredYAML(ctx, c, gvrFor(ctx, c, def), def.Namespaced, ns, name)
}

// ApplyYAML 校验后更新资源；resourceVersion 不一致返回 ErrConflict。
func ApplyYAML(ctx context.Context, c *Client, kind, ns, name, yamlStr string) (string, error) {
	def, ok := ResDefs[kind]
	if !ok {
		return "", fmt.Errorf("%w: 不支持的资源类型 %s", ErrBadRequest, kind)
	}
	return applyUnstructuredYAML(ctx, c, gvrFor(ctx, c, def), def.Namespaced, ns, name, yamlStr)
}

func DeleteResource(ctx context.Context, c *Client, kind, ns, name string) error {
	def, ok := ResDefs[kind]
	if !ok {
		return fmt.Errorf("%w: 不支持的资源类型 %s", ErrBadRequest, kind)
	}
	if def.Namespaced && ns == "" {
		return fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	gvr := gvrFor(ctx, c, def)
	if def.Namespaced {
		return c.Dynamic.Resource(gvr).Namespace(ns).Delete(ctx, name, metav1.DeleteOptions{})
	}
	return c.Dynamic.Resource(gvr).Delete(ctx, name, metav1.DeleteOptions{})
}

// CreateResourceYAML 根据 YAML 中的 apiVersion/kind 通过 Discovery 解析资源类型并创建（可用于创建任意 K8s 资源，含 CRD 实例）。
func CreateResourceYAML(ctx context.Context, c *Client, yamlStr string) (map[string]any, error) {
	if strings.TrimSpace(yamlStr) == "" {
		return nil, fmt.Errorf("%w: YAML 为空", ErrBadRequest)
	}
	var m map[string]any
	if err := sigsyaml.Unmarshal([]byte(yamlStr), &m); err != nil {
		return nil, fmt.Errorf("%w: YAML 解析失败: %v", ErrBadRequest, err)
	}
	apiVersion, _ := m["apiVersion"].(string)
	kind, _ := m["kind"].(string)
	if apiVersion == "" || kind == "" {
		return nil, fmt.Errorf("%w: YAML 必须包含 apiVersion 与 kind", ErrBadRequest)
	}
	meta, _ := m["metadata"].(map[string]any)
	if meta == nil {
		return nil, fmt.Errorf("%w: YAML 缺少 metadata", ErrBadRequest)
	}
	name, _ := meta["name"].(string)
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: YAML 缺少 metadata.name", ErrBadRequest)
	}
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return nil, fmt.Errorf("%w: apiVersion 格式错误: %v", ErrBadRequest, err)
	}
	resList, err := c.Typed.Discovery().ServerResourcesForGroupVersion(apiVersion)
	if err != nil {
		return nil, fmt.Errorf("%w: 集群中不存在资源类型 %s (%s)", ErrBadRequest, kind, apiVersion)
	}
	var ar *metav1.APIResource
	for i := range resList.APIResources {
		r := &resList.APIResources[i]
		if r.Kind == kind && !strings.Contains(r.Name, "/") {
			ar = r
			break
		}
	}
	if ar == nil {
		return nil, fmt.Errorf("%w: 集群中不存在资源类型 %s (%s)", ErrBadRequest, kind, apiVersion)
	}
	ns := ""
	if ar.Namespaced {
		ns, _ = meta["namespace"].(string)
		if strings.TrimSpace(ns) == "" {
			ns = "default"
			meta["namespace"] = ns
		}
	} else {
		delete(meta, "namespace")
	}
	for _, k := range []string{"managedFields", "uid", "resourceVersion", "creationTimestamp", "generation", "selfLink"} {
		delete(meta, k)
	}
	delete(m, "status")
	obj := &unstructured.Unstructured{Object: m}
	gvr := gv.WithResource(ar.Name)
	var created *unstructured.Unstructured
	if ar.Namespaced {
		created, err = c.Dynamic.Resource(gvr).Namespace(ns).Create(ctx, obj, metav1.CreateOptions{})
	} else {
		created, err = c.Dynamic.Resource(gvr).Create(ctx, obj, metav1.CreateOptions{})
	}
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("%w: 同名资源已存在: %s %s", ErrConflict, kind, meta["name"])
		}
		return nil, err
	}
	return map[string]any{
		"apiVersion": created.GetAPIVersion(), "kind": created.GetKind(),
		"namespace": created.GetNamespace(), "name": created.GetName(),
	}, nil
}

// Scale 调整 Deployment/StatefulSet 副本数。
func Scale(ctx context.Context, c *Client, kind, ns, name string, replicas int32) error {
	def, ok := ResDefs[kind]
	if !ok || def.GVR.Group != "apps" {
		return fmt.Errorf("%w: 只有 Deployment/StatefulSet 支持伸缩", ErrBadRequest)
	}
	patch := map[string]any{"spec": map[string]any{"replicas": replicas}}
	b, _ := json.Marshal(patch)
	_, err := c.Dynamic.Resource(def.GVR).Namespace(ns).Patch(ctx, name, types.MergePatchType, b, metav1.PatchOptions{})
	return err
}

// Restart 触发滚动重启（写模板 annotation，与 kubectl rollout restart 等价）。
func Restart(ctx context.Context, c *Client, kind, ns, name string) error {
	def, ok := ResDefs[kind]
	if !ok || def.GVR.Group != "apps" {
		return fmt.Errorf("%w: 只有工作负载支持重启", ErrBadRequest)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	patch := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{"annotations": map[string]any{"kubectl.kubernetes.io/restartedAt": now}}}}}
	b, _ := json.Marshal(patch)
	_, err := c.Dynamic.Resource(def.GVR).Namespace(ns).Patch(ctx, name, types.MergePatchType, b, metav1.PatchOptions{})
	return err
}

// UpdateImage 修改 Deployment/StatefulSet/DaemonSet 中指定容器的镜像。
func UpdateImage(ctx context.Context, c *Client, kind, ns, name, container, image string) error {
	if image == "" || container == "" {
		return fmt.Errorf("%w: container 和 image 必填", ErrBadRequest)
	}
	def, ok := ResDefs[kind]
	if !ok || def.GVR.Group != "apps" {
		return fmt.Errorf("%w: 只有工作负载支持修改镜像", ErrBadRequest)
	}
	obj, err := c.Dynamic.Resource(def.GVR).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	containers, found, err := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
	if err != nil || !found {
		return errors.New("未找到容器定义")
	}
	matched := false
	for i := range containers {
		cm, ok := containers[i].(map[string]any)
		if !ok {
			continue
		}
		if cm["name"] == container {
			cm["image"] = image
			matched = true
		}
	}
	if !matched {
		return fmt.Errorf("%w: 容器 %s 不存在", ErrBadRequest, container)
	}
	if err := unstructured.SetNestedSlice(obj.Object, containers, "spec", "template", "spec", "containers"); err != nil {
		return err
	}
	_, err = c.Dynamic.Resource(def.GVR).Namespace(ns).Update(ctx, obj, metav1.UpdateOptions{})
	return err
}

// SetNodeSchedulable 设置节点可调度性（cordon/uncordon）。
func SetNodeSchedulable(ctx context.Context, c *Client, name string, schedulable bool) error {
	unsched := !schedulable
	patch := map[string]any{"spec": map[string]any{"unschedulable": unsched}}
	b, _ := json.Marshal(patch)
	_, err := c.Dynamic.Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}).
		Patch(ctx, name, types.MergePatchType, b, metav1.PatchOptions{})
	return err
}

// DeleteNode 从集群删除 Node 对象（不会卸载 kubelet，仅用于排障/清理）。
func DeleteNode(ctx context.Context, c *Client, name string) error {
	return c.Typed.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{})
}
