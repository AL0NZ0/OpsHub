package kube

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DataEntry 是 ConfigMap / Secret 中的一条数据（Secret 的值已从 base64 解码为明文）。
type DataEntry struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Base64 string `json:"base64,omitempty"`
	Binary bool   `json:"binary"`
	Bytes  int    `json:"bytes"`
	Source string `json:"source"`
}

// DecodedData 是 ConfigMap / Secret 的解码后数据视图，供「查看数据」抽屉使用。
type DecodedData struct {
	Kind      string      `json:"kind"`
	Namespace string      `json:"namespace"`
	Name      string      `json:"name"`
	Type      string      `json:"type,omitempty"`
	Immutable bool        `json:"immutable"`
	Entries   []DataEntry `json:"entries"`
}

const (
	dataPreviewMaxEntries = 3
	dataPreviewMaxRunes   = 80
)

// isTextBytes 判断字节内容能否按 UTF-8 文本直接展示（排除非法 UTF-8、NUL 与其他控制字符）。
func isTextBytes(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if r == 0 {
			return false
		}
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func truncateRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
}

func makeDataEntry(key string, b []byte, source string) DataEntry {
	e := DataEntry{Key: key, Bytes: len(b), Source: source}
	if isTextBytes(b) {
		e.Value = string(b)
	} else {
		// 二进制内容不在 JSON 里塞乱码，保留 base64 原文供前端展示/复制
		e.Binary = true
		e.Base64 = base64.StdEncoding.EncodeToString(b)
	}
	return e
}

func configMapEntries(cm *corev1.ConfigMap) []DataEntry {
	out := make([]DataEntry, 0, len(cm.Data)+len(cm.BinaryData))
	for k, v := range cm.Data {
		out = append(out, makeDataEntry(k, []byte(v), "data"))
	}
	for k, v := range cm.BinaryData {
		out = append(out, makeDataEntry(k, v, "binaryData"))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func secretEntries(s *corev1.Secret) []DataEntry {
	out := make([]DataEntry, 0, len(s.Data))
	for k, v := range s.Data {
		out = append(out, makeDataEntry(k, v, "data"))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// buildDataPreview 生成列表页预览：按 key 排序取前 3 项，文本值截断到 80 字符，二进制只给字节数。
// 仅用于 ConfigMap 等非敏感资源；Secret 列表禁止调用（列表中不能出现任何值）。
func buildDataPreview(entries []DataEntry) []map[string]any {
	n := len(entries)
	if n > dataPreviewMaxEntries {
		n = dataPreviewMaxEntries
	}
	out := make([]map[string]any, 0, n)
	for _, e := range entries[:n] {
		item := map[string]any{"key": e.Key, "binary": e.Binary, "bytes": e.Bytes}
		if !e.Binary {
			item["value"] = truncateRunes(e.Value, dataPreviewMaxRunes)
		}
		out = append(out, item)
	}
	return out
}

// GetResourceData 返回 ConfigMap / Secret 解码后的完整数据。
// Secrets 的 Data 由 client-go 完成 base64 解码，这里再按 UTF-8 文本/二进制分类。
func GetResourceData(ctx context.Context, c *Client, kind, ns, name string) (*DecodedData, error) {
	if strings.TrimSpace(ns) == "" {
		return nil, fmt.Errorf("%w: 缺少 namespace", ErrBadRequest)
	}
	switch kind {
	case "configmaps":
		cm, err := c.Typed.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return &DecodedData{
			Kind:      "ConfigMap",
			Namespace: cm.Namespace,
			Name:      cm.Name,
			Immutable: cm.Immutable != nil && *cm.Immutable,
			Entries:   configMapEntries(cm),
		}, nil
	case "secrets":
		s, err := c.Typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return &DecodedData{
			Kind:      "Secret",
			Namespace: s.Namespace,
			Name:      s.Name,
			Type:      string(s.Type),
			Immutable: s.Immutable != nil && *s.Immutable,
			Entries:   secretEntries(s),
		}, nil
	default:
		return nil, fmt.Errorf("%w: 仅支持读取 configmaps 与 secrets 的数据", ErrBadRequest)
	}
}
