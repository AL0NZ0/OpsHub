package topology

import (
	"errors"
	"math"
	"regexp"
	"strings"

	"opshub/internal/store"
)

const (
	MaxNodes   = 200
	MaxEdges   = 400
	MaxNS      = 64
	MaxExprLen = 2000
	// MaxPositions 是坐标条数上限。自动发现节点的坐标也存这里（不在 nodes 里），
	// 所以给得比 MaxNodes 宽；只做容量保护，防止异常前端把整份 JSONB 文档撑爆。
	MaxPositions = 1000
	// AutoNodePrefix 是自动发现节点 ID 的前缀，手工节点不允许使用，避免两边撞 ID。
	AutoNodePrefix = "k8s:"
)

var (
	idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)
	// 连线端点允许带命名空间路径（如自动发现节点 k8s:svc:default/web）
	endpointPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)
	nsPattern       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,61}[a-z0-9])?$`)
)

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// NormalizeDoc 清洗并校验拓扑文档，所有写入路径都必须先过这里：
// 去掉首尾空白、去重、限制长度与数量，避免把前端未校验的内容原样落库。
func NormalizeDoc(doc *store.TopologyDoc) error {
	if doc == nil {
		return errors.New("拓扑内容不能为空")
	}
	// 自动发现范围
	seenNS := map[string]bool{}
	ns := make([]string, 0, len(doc.Discovery.Namespaces))
	for _, n := range doc.Discovery.Namespaces {
		n = strings.TrimSpace(n)
		if n == "" || seenNS[n] {
			continue
		}
		if !nsPattern.MatchString(n) {
			return errors.New("自动发现范围包含非法命名空间: " + n)
		}
		seenNS[n] = true
		ns = append(ns, n)
		if len(ns) > MaxNS {
			return errors.New("自动发现的命名空间不能超过 64 个")
		}
	}
	doc.Discovery.Namespaces = ns

	// 手工节点
	if len(doc.Nodes) > MaxNodes {
		return errors.New("手工节点数量不能超过 200 个")
	}
	seenID := map[string]bool{}
	nodes := make([]store.TopologyNode, 0, len(doc.Nodes))
	for _, n := range doc.Nodes {
		n.ID = strings.TrimSpace(n.ID)
		n.Name = strings.TrimSpace(n.Name)
		n.Role = strings.TrimSpace(n.Role)
		n.Note = strings.TrimSpace(n.Note)
		if !idPattern.MatchString(n.ID) {
			return errors.New("节点 ID 非法: " + n.ID)
		}
		if strings.HasPrefix(n.ID, AutoNodePrefix) {
			return errors.New("节点 ID 不能以 k8s: 开头（保留给自动发现的节点）: " + n.ID)
		}
		if seenID[n.ID] {
			return errors.New("节点 ID 重复: " + n.ID)
		}
		seenID[n.ID] = true
		if n.Name == "" {
			return errors.New("节点名称不能为空")
		}
		if len([]rune(n.Name)) > 64 {
			return errors.New("节点名称不能超过 64 个字符: " + n.Name)
		}
		if len([]rune(n.Role)) > 24 {
			return errors.New("节点类型不能超过 24 个字符: " + n.Name)
		}
		if len([]rune(n.Note)) > 300 {
			return errors.New("节点备注不能超过 300 个字符: " + n.Name)
		}
		if n.Metric != nil {
			m := n.Metric
			m.DatasourceID = strings.TrimSpace(m.DatasourceID)
			m.Selector = strings.TrimSpace(m.Selector)
			m.RequestExpr = strings.TrimSpace(m.RequestExpr)
			m.ErrorExpr = strings.TrimSpace(m.ErrorExpr)
			m.LatencyExpr = strings.TrimSpace(m.LatencyExpr)
			m.HealthExpr = strings.TrimSpace(m.HealthExpr)
			if m.DatasourceID == "" && m.Selector == "" && m.RequestExpr == "" && m.ErrorExpr == "" && m.LatencyExpr == "" && m.HealthExpr == "" {
				n.Metric = nil
			} else {
				if m.DatasourceID == "" {
					return errors.New("节点已填写指标查询，必须选择数据源: " + n.Name)
				}
				if len(m.DatasourceID) > 64 {
					return errors.New("数据源 ID 非法: " + n.Name)
				}
				for _, expr := range []string{m.Selector, m.RequestExpr, m.ErrorExpr, m.LatencyExpr, m.HealthExpr} {
					if len(expr) > MaxExprLen || hasControlChars(expr) {
						return errors.New("指标查询过长或包含控制字符: " + n.Name)
					}
				}
			}
		}
		nodes = append(nodes, n)
	}
	doc.Nodes = nodes

	// 手工连线
	if len(doc.Edges) > MaxEdges {
		return errors.New("连线数量不能超过 400 条")
	}
	seenEdge := map[string]bool{}
	edges := make([]store.TopologyEdge, 0, len(doc.Edges))
	for _, e := range doc.Edges {
		e.Source = strings.TrimSpace(e.Source)
		e.Target = strings.TrimSpace(e.Target)
		e.Relation = strings.TrimSpace(e.Relation)
		if !endpointPattern.MatchString(e.Source) || !endpointPattern.MatchString(e.Target) {
			return errors.New("连线端点非法")
		}
		if e.Source == e.Target {
			return errors.New("连线两端不能是同一个节点")
		}
		if e.Relation == "" {
			e.Relation = "调用"
		}
		if len([]rune(e.Relation)) > 12 {
			return errors.New("连线关系不能超过 12 个字符")
		}
		key := e.Source + "->" + e.Target
		if seenEdge[key] {
			continue
		}
		seenEdge[key] = true
		edges = append(edges, e)
	}
	doc.Edges = edges

	// 坐标：只保留仍然存在的节点（手工节点或自动发现节点），并限制在合理画布范围内。
	// 自动发现节点不在文档里，没法校验存在性，但 key 的形状必须合法：
	// 否则任意长度的字符串都能作为 key 留在 positions 里，整份文档会被撑大。
	if len(doc.Positions) > MaxPositions {
		return errors.New("节点坐标数量不能超过 1000 个")
	}
	pos := map[string]store.TopologyPos{}
	for id, p := range doc.Positions {
		if !endpointPattern.MatchString(id) {
			continue
		}
		if seenID[id] || strings.HasPrefix(id, AutoNodePrefix) {
			if !math.IsNaN(p.X) && !math.IsInf(p.X, 0) && !math.IsNaN(p.Y) && !math.IsInf(p.Y, 0) {
				p.X = math.Round(clampCoord(p.X)*10) / 10
				p.Y = math.Round(clampCoord(p.Y)*10) / 10
				pos[id] = p
			}
		}
	}
	doc.Positions = pos
	return nil
}

func clampCoord(v float64) float64 {
	const limit = 20000
	if v > limit {
		return limit
	}
	if v < -limit {
		return -limit
	}
	return v
}
