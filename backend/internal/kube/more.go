package kube

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ReplicaSets 列出 ReplicaSet（Deployment 底层的副本集，排障时查看滚动更新状态用）。
func ReplicaSets(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rs := &list.Items[i]
		desired := int32(1)
		if rs.Spec.Replicas != nil {
			desired = *rs.Spec.Replicas
		}
		var imgs []string
		for _, ct := range rs.Spec.Template.Spec.Containers {
			imgs = append(imgs, ct.Image)
		}
		owner := ""
		if len(rs.OwnerReferences) > 0 {
			owner = rs.OwnerReferences[0].Kind + "/" + rs.OwnerReferences[0].Name
		}
		out = append(out, map[string]any{
			"namespace": rs.Namespace, "name": rs.Name, "desired": desired,
			"ready":    fmt.Sprintf("%d/%d", rs.Status.ReadyReplicas, desired),
			"readyNum": rs.Status.ReadyReplicas, "available": rs.Status.AvailableReplicas,
			"owner": owner, "images": imgs, "labels": rs.Labels,
			"createdAt": ts(rs.CreationTimestamp), "age": humanAge(rs.CreationTimestamp),
		})
	}
	return out, nil
}

func hpaGVRFor(ctx context.Context, c *Client) schema.GroupVersionResource {
	for _, ver := range []string{"v2", "v2beta2", "v2beta1"} {
		if _, err := c.Typed.Discovery().ServerResourcesForGroupVersion("autoscaling/" + ver); err == nil {
			return schema.GroupVersionResource{Group: "autoscaling", Version: ver, Resource: "horizontalpodautoscalers"}
		}
	}
	return schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}
}

// HPAs 列出 HorizontalPodAutoscaler（兼容 v2/v2beta2/v2beta1）。
func HPAs(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	gvr := hpaGVRFor(ctx, c)
	var (
		list *unstructured.UnstructuredList
		err  error
	)
	if ns != "" {
		list, err = c.Dynamic.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{})
	} else {
		list, err = c.Dynamic.Resource(gvr).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		u := &list.Items[i]
		tk, _, _ := unstructured.NestedString(u.Object, "spec", "scaleTargetRef", "kind")
		tn, _, _ := unstructured.NestedString(u.Object, "spec", "scaleTargetRef", "name")
		minR, found, _ := unstructured.NestedInt64(u.Object, "spec", "minReplicas")
		if !found {
			minR = 1
		}
		maxR, _, _ := unstructured.NestedInt64(u.Object, "spec", "maxReplicas")
		cur, _, _ := unstructured.NestedInt64(u.Object, "status", "currentReplicas")
		desired, _, _ := unstructured.NestedInt64(u.Object, "status", "desiredReplicas")
		if desired == 0 {
			desired = cur
		}
		metrics, _, _ := unstructured.NestedSlice(u.Object, "spec", "metrics")
		out = append(out, map[string]any{
			"namespace": u.GetNamespace(), "name": u.GetName(), "target": tk + "/" + tn,
			"min": minR, "max": maxR, "current": cur, "desired": desired,
			"metricsCount": len(metrics), "labels": u.GetLabels(),
			"createdAt": u.GetCreationTimestamp().UTC().Format(time.RFC3339),
			"age":       humanAge(u.GetCreationTimestamp()),
		})
	}
	return out, nil
}

// PVs 列出集群级 PersistentVolume。
func PVs(ctx context.Context, c *Client) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		pv := &list.Items[i]
		var modes []string
		for _, m := range pv.Spec.AccessModes {
			modes = append(modes, string(m))
		}
		claim := ""
		if pv.Spec.ClaimRef != nil {
			claim = pv.Spec.ClaimRef.Namespace + "/" + pv.Spec.ClaimRef.Name
		}
		capQ := pv.Spec.Capacity[corev1.ResourceStorage]
		out = append(out, map[string]any{
			"name": pv.Name, "status": string(pv.Status.Phase),
			"capacity":    capQ.String(),
			"accessModes": strings.Join(modes, ","), "reclaimPolicy": string(pv.Spec.PersistentVolumeReclaimPolicy),
			"storageClass": pv.Spec.StorageClassName, "claim": claim,
			"reason": pv.Status.Reason, "labels": pv.Labels,
			"createdAt": ts(pv.CreationTimestamp), "age": humanAge(pv.CreationTimestamp),
		})
	}
	return out, nil
}

// NetworkPolicies 列出 NetworkPolicy。
func NetworkPolicies(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.NetworkingV1().NetworkPolicies(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		np := &list.Items[i]
		types := make([]string, 0, len(np.Spec.PolicyTypes))
		for _, t := range np.Spec.PolicyTypes {
			types = append(types, string(t))
		}
		out = append(out, map[string]any{
			"namespace": np.Namespace, "name": np.Name,
			"podSelector": metav1.FormatLabelSelector(&np.Spec.PodSelector),
			"policyTypes": strings.Join(types, ","), "ingress": len(np.Spec.Ingress), "egress": len(np.Spec.Egress),
			"labels": np.Labels, "createdAt": ts(np.CreationTimestamp), "age": humanAge(np.CreationTimestamp),
		})
	}
	return out, nil
}

// ServiceAccounts 列出 ServiceAccount。
func ServiceAccounts(ctx context.Context, c *Client, ns string) ([]map[string]any, error) {
	list, err := c.Typed.CoreV1().ServiceAccounts(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		sa := &list.Items[i]
		out = append(out, map[string]any{
			"namespace": sa.Namespace, "name": sa.Name,
			"secretCount": len(sa.Secrets), "imagePullSecretCount": len(sa.ImagePullSecrets),
			"automount": sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken,
			"labels":    sa.Labels, "createdAt": ts(sa.CreationTimestamp), "age": humanAge(sa.CreationTimestamp),
		})
	}
	return out, nil
}
