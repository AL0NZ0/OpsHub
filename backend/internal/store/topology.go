package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrConflict 表示乐观锁版本不匹配（拓扑文档被其他人先保存了）。
var ErrConflict = errors.New("conflict")

// TopologyDiscovery 是自动发现范围：只看这些命名空间里的 Ingress / Service / 工作负载。
// 为空表示不启用自动发现，页面只展示手工维护的业务拓扑。
type TopologyDiscovery struct {
	Namespaces []string `json:"namespaces"`
}

// TopologyMetric 是手工节点绑定的指标查询。Selector 走标准指标名自动生成查询；
// 四个 Expr 都可单独覆盖，留空则使用标准表达式。
type TopologyMetric struct {
	DatasourceID string `json:"datasourceId"`
	Selector     string `json:"selector,omitempty"`
	RequestExpr  string `json:"requestExpr,omitempty"`
	ErrorExpr    string `json:"errorExpr,omitempty"`
	LatencyExpr  string `json:"latencyExpr,omitempty"`
	HealthExpr   string `json:"healthExpr,omitempty"`
}

// TopologyNode 是手工维护的节点（业务组件、外部依赖、存储、实例……）。
// K8s 自动发现的节点不落库，只有 manual 节点在这里。
type TopologyNode struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Role   string          `json:"role"`
	Note   string          `json:"note,omitempty"`
	Metric *TopologyMetric `json:"metric,omitempty"`
}

// TopologyEdge 是手工声明的依赖关系，可连接手工节点，也可连接自动发现的节点。
type TopologyEdge struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	Relation string `json:"relation"`
}

type TopologyPos struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// TopologyDoc 是每集群一份的拓扑配置文档。Version 用于乐观锁：
// 保存时带上当前看到的版本号，别人先保存过就返回冲突，避免两个标签页互相覆盖。
type TopologyDoc struct {
	Discovery TopologyDiscovery      `json:"discovery"`
	Nodes     []TopologyNode         `json:"nodes"`
	Edges     []TopologyEdge         `json:"edges"`
	Positions map[string]TopologyPos `json:"positions"`
	Version   int                    `json:"version"`
	UpdatedBy string                 `json:"updatedBy,omitempty"`
	UpdatedAt *time.Time             `json:"updatedAt,omitempty"`
}

func NewEmptyTopologyDoc() *TopologyDoc {
	return &TopologyDoc{
		Discovery: TopologyDiscovery{Namespaces: []string{}},
		Nodes:     []TopologyNode{},
		Edges:     []TopologyEdge{},
		Positions: map[string]TopologyPos{},
	}
}

// GetTopology 返回集群的拓扑配置；从未保存过时返回空文档（version 0），不当作错误。
func (s *Store) GetTopology(ctx context.Context, clusterID string) (*TopologyDoc, error) {
	if !isUUID(clusterID) {
		return nil, ErrNotFound
	}
	doc := NewEmptyTopologyDoc()
	var raw []byte
	var updatedAt time.Time
	err := s.Pool.QueryRow(ctx, `SELECT doc, version, updated_by, updated_at FROM cluster_topologies WHERE cluster_id=$1`, clusterID).
		Scan(&raw, &doc.Version, &doc.UpdatedBy, &updatedAt)
	if isNoRows(err) {
		return doc, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, doc); err != nil {
		return nil, err
	}
	if doc.Positions == nil {
		doc.Positions = map[string]TopologyPos{}
	}
	if doc.Nodes == nil {
		doc.Nodes = []TopologyNode{}
	}
	if doc.Edges == nil {
		doc.Edges = []TopologyEdge{}
	}
	doc.UpdatedAt = &updatedAt
	return doc, nil
}

// SaveTopology 按 version 做乐观锁保存，返回保存后的文档（新版本号与更新时间）。
// 调用方负责校验文档内容（topology.NormalizeDoc）。
func (s *Store) SaveTopology(ctx context.Context, clusterID string, doc *TopologyDoc, updatedBy string) (*TopologyDoc, error) {
	if !isUUID(clusterID) {
		return nil, ErrNotFound
	}
	body, err := json.Marshal(struct {
		Discovery TopologyDiscovery      `json:"discovery"`
		Nodes     []TopologyNode         `json:"nodes"`
		Edges     []TopologyEdge         `json:"edges"`
		Positions map[string]TopologyPos `json:"positions"`
	}{doc.Discovery, doc.Nodes, doc.Edges, doc.Positions})
	if err != nil {
		return nil, err
	}
	var savedVersion int
	var savedAt time.Time
	if doc.Version == 0 {
		err = s.Pool.QueryRow(ctx, `
			INSERT INTO cluster_topologies(cluster_id, doc, version, updated_by, updated_at)
			VALUES ($1, $2, 1, $3, now())
			ON CONFLICT (cluster_id) DO NOTHING
			RETURNING version, updated_at`, clusterID, body, updatedBy).Scan(&savedVersion, &savedAt)
		if isNoRows(err) {
			return nil, ErrConflict
		}
	} else {
		err = s.Pool.QueryRow(ctx, `
			UPDATE cluster_topologies SET doc=$2, version=version+1, updated_by=$3, updated_at=now()
			WHERE cluster_id=$1 AND version=$4
			RETURNING version, updated_at`, clusterID, body, updatedBy, doc.Version).Scan(&savedVersion, &savedAt)
		if isNoRows(err) {
			return nil, ErrConflict
		}
	}
	if err != nil {
		return nil, err
	}
	doc.Version = savedVersion
	doc.UpdatedBy = updatedBy
	doc.UpdatedAt = &savedAt
	return doc, nil
}
