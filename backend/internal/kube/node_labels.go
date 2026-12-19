package kube

import (
	"context"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type NodeLabelChange struct {
	UID    string  `json:"uid"`
	Action string  `json:"action"`
	Key    string  `json:"key"`
	Value  *string `json:"value"`
}

func ChangeNodeLabel(ctx context.Context, c *Client, name string, change NodeLabelChange) (map[string]string, error) {
	if len(validation.IsDNS1123Subdomain(name)) != 0 || change.UID == "" || (change.Action != "add" && change.Action != "remove") {
		return nil, fmt.Errorf("%w：请检查节点名称、UID 和操作类型", ErrBadRequest)
	}
	if len(validation.IsQualifiedName(change.Key)) != 0 {
		return nil, fmt.Errorf("%w：标签键须为合法的 Kubernetes 标签名，可含 DNS 前缀", ErrBadRequest)
	}
	if change.Value == nil || len(validation.IsValidLabelValue(*change.Value)) != 0 {
		return nil, fmt.Errorf("%w：请提供标签值，可为空字符串，最长 63 个字符，非空时以字母或数字开头和结尾", ErrBadRequest)
	}
	nodes := c.Typed.CoreV1().Nodes()
	node, err := nodes.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	old, exists := node.Labels[change.Key]
	if string(node.UID) != change.UID || (change.Action == "add" && exists) || (change.Action == "remove" && (!exists || old != *change.Value)) {
		return nil, apierrors.NewConflict(schema.GroupResource{Resource: "nodes"}, name, fmt.Errorf("节点或标签已变化"))
	}
	// 以刚读取的版本提交单个键，避免覆盖其他标签或误改同名重建节点。
	var value any
	if change.Action == "add" {
		value = *change.Value
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": node.ResourceVersion, "labels": map[string]any{change.Key: value}}})
	if err != nil {
		return nil, err
	}
	updated, err := nodes.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return nil, err
	}
	return updated.Labels, nil
}
