package kube

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var crdGVR = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}

func anyStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return fmt.Sprintf("%d", t)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func anyStrs(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s := anyStr(x); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ListCRDs 返回集群内所有 CustomResourceDefinition 的摘要。
func ListCRDs(ctx context.Context, c *Client) ([]map[string]any, error) {
	list, err := c.Dynamic.Resource(crdGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		u := &list.Items[i]
		group, _, _ := unstructured.NestedString(u.Object, "spec", "group")
		scope, _, _ := unstructured.NestedString(u.Object, "spec", "scope")
		names, _, _ := unstructured.NestedMap(u.Object, "spec", "names")
		plural := anyStr(names["plural"])
		kind := anyStr(names["kind"])
		singular := anyStr(names["singular"])
		shortNames := anyStrs(names["shortNames"])
		categories := anyStrs(names["categories"])
		versions, served := []string{}, []string{}
		storageVersion := ""
		if vs, ok := u.Object["spec"].(map[string]any)["versions"].([]any); ok {
			for _, v := range vs {
				vm, _ := v.(map[string]any)
				ver := anyStr(vm["name"])
				if ver == "" {
					continue
				}
				versions = append(versions, ver)
				if b, _ := vm["served"].(bool); b {
					served = append(served, ver)
				}
				if b, _ := vm["storage"].(bool); b {
					storageVersion = ver
				}
			}
		}
		out = append(out, map[string]any{
			"name": u.GetName(), "group": group, "kind": kind, "plural": plural, "singular": singular,
			"shortNames": shortNames, "categories": categories, "scope": scope,
			"versions": versions, "servedVersions": served, "storageVersion": storageVersion,
			"createdAt": u.GetCreationTimestamp().UTC().Format(time.RFC3339),
			"age":       humanAge(u.GetCreationTimestamp()),
			"labels":    u.GetLabels(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		gi, gj := out[i]["group"].(string), out[j]["group"].(string)
		if gi != gj {
			return gi < gj
		}
		return out[i]["kind"].(string) < out[j]["kind"].(string)
	})
	return out, nil
}

// customScope 查询 CRD 得到作用域与 Kind。
func customScope(ctx context.Context, c *Client, group, plural string) (namespaced bool, kind string, err error) {
	crd, err := c.Dynamic.Resource(crdGVR).Get(ctx, plural+"."+group, metav1.GetOptions{})
	if err != nil {
		return false, "", err
	}
	scope, _, _ := unstructured.NestedString(crd.Object, "spec", "scope")
	kind, _, _ = unstructured.NestedString(crd.Object, "spec", "names", "kind")
	return scope == "Namespaced", kind, nil
}

func customGVR(group, version, plural string) (schema.GroupVersionResource, error) {
	if strings.TrimSpace(group) == "" || strings.TrimSpace(version) == "" || strings.TrimSpace(plural) == "" {
		return schema.GroupVersionResource{}, fmt.Errorf("%w: group/version/plural 不能为空", ErrBadRequest)
	}
	return schema.GroupVersionResource{Group: group, Version: version, Resource: plural}, nil
}

// ListCustomResources 列出某个 CRD 的实例（namespaced 且 ns 为空时列出全部命名空间）。
func ListCustomResources(ctx context.Context, c *Client, group, version, plural, ns string) (map[string]any, error) {
	gvr, err := customGVR(group, version, plural)
	if err != nil {
		return nil, err
	}
	if _, err := c.Typed.Discovery().ServerResourcesForGroupVersion(group + "/" + version); err != nil {
		return nil, fmt.Errorf("%w: 集群中不存在版本 %s/%s（CRD 可能已变更或未提供该版本）", ErrBadRequest, group, version)
	}
	namespaced, kind, err := customScope(ctx, c, group, plural)
	if err != nil {
		return nil, err
	}
	var list *unstructured.UnstructuredList
	if namespaced && ns != "" {
		list, err = c.Dynamic.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{})
	} else {
		list, err = c.Dynamic.Resource(gvr).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, err
	}
	items := list.Items
	sort.Slice(items, func(i, j int) bool {
		if items[i].GetNamespace() != items[j].GetNamespace() {
			return items[i].GetNamespace() < items[j].GetNamespace()
		}
		return items[i].GetName() < items[j].GetName()
	})
	rows := make([]map[string]any, 0, len(items))
	for i := range items {
		u := &items[i]
		rows = append(rows, map[string]any{
			"namespace": u.GetNamespace(), "name": u.GetName(), "kind": kind,
			"apiVersion": u.GetAPIVersion(), "labels": u.GetLabels(),
			"status": crStatus(u), "summary": crSummary(u),
			"createdAt": u.GetCreationTimestamp().UTC().Format(time.RFC3339),
			"age":       humanAge(u.GetCreationTimestamp()),
		})
	}
	return map[string]any{
		"items": rows, "count": len(rows), "kind": kind, "group": group, "version": version, "plural": plural,
		"scope": map[bool]string{true: "Namespaced", false: "Cluster"}[namespaced], "namespaced": namespaced,
	}, nil
}

// crStatus 尽力从 status 中提取可读状态（兼容 ArgoCD 的 health/sync 与常见 phase/state）。
func crStatus(u *unstructured.Unstructured) string {
	health, _, _ := unstructured.NestedString(u.Object, "status", "health", "status")
	syncSt, _, _ := unstructured.NestedString(u.Object, "status", "sync", "status")
	if health != "" || syncSt != "" {
		if health != "" && syncSt != "" {
			return health + " / " + syncSt
		}
		if health != "" {
			return health
		}
		return syncSt
	}
	for _, p := range [][]string{{"status", "phase"}, {"status", "state"}, {"status", "status"}} {
		if v, _, _ := unstructured.NestedString(u.Object, p...); v != "" {
			return v
		}
	}
	if conds, found, _ := unstructured.NestedSlice(u.Object, "status", "conditions"); found {
		for _, c := range conds {
			m, _ := c.(map[string]any)
			if anyStr(m["type"]) == "Ready" {
				if s := anyStr(m["status"]); s != "" {
					if s == "True" {
						return "Ready"
					}
					return "NotReady"
				}
			}
		}
	}
	if rep, found, _ := unstructured.NestedInt64(u.Object, "status", "replicas"); found && rep >= 0 {
		return fmt.Sprintf("%d replicas", rep)
	}
	return ""
}

// crSummary 摘要展示 spec 顶层标量字段（最多 4 个）。
func crSummary(u *unstructured.Unstructured) string {
	spec, ok := u.Object["spec"].(map[string]any)
	if !ok {
		return ""
	}
	keys := make([]string, 0, len(spec))
	for k := range spec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, 4)
	for _, k := range keys {
		s := anyStr(spec[k])
		if s == "" {
			continue
		}
		if len([]rune(s)) > 36 {
			s = string([]rune(s)[:36]) + "…"
		}
		parts = append(parts, k+"="+s)
		if len(parts) >= 4 {
			break
		}
	}
	return strings.Join(parts, ", ")
}

func GetCustomYAML(ctx context.Context, c *Client, group, version, plural, ns, name string) (string, error) {
	gvr, err := customGVR(group, version, plural)
	if err != nil {
		return "", err
	}
	namespaced, _, err := customScope(ctx, c, group, plural)
	if err != nil {
		return "", err
	}
	if namespaced && ns == "" {
		return "", fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	return getUnstructuredYAML(ctx, c, gvr, namespaced, ns, name)
}

func ApplyCustomYAML(ctx context.Context, c *Client, group, version, plural, ns, name, yamlStr string) (string, error) {
	gvr, err := customGVR(group, version, plural)
	if err != nil {
		return "", err
	}
	namespaced, _, err := customScope(ctx, c, group, plural)
	if err != nil {
		return "", err
	}
	return applyUnstructuredYAML(ctx, c, gvr, namespaced, ns, name, yamlStr)
}

func DeleteCustomResource(ctx context.Context, c *Client, group, version, plural, ns, name string) error {
	gvr, err := customGVR(group, version, plural)
	if err != nil {
		return err
	}
	namespaced, _, err := customScope(ctx, c, group, plural)
	if err != nil {
		return err
	}
	if namespaced && ns == "" {
		return fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	if namespaced {
		return c.Dynamic.Resource(gvr).Namespace(ns).Delete(ctx, name, metav1.DeleteOptions{})
	}
	return c.Dynamic.Resource(gvr).Delete(ctx, name, metav1.DeleteOptions{})
}
