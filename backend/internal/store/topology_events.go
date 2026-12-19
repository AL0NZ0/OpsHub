package store

import (
	"context"
	"time"
)

// TopologyEvent 记录拓扑节点生效状态的翻转（只记录 ok / degraded / bad）。
// From 为空表示首次观测到的基线，不算一次翻转。
type TopologyEvent struct {
	ID       int64     `json:"id"`
	NodeID   string    `json:"nodeId"`
	NodeName string    `json:"nodeName"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	At       time.Time `json:"at"`
}

// RecordTopologyState 幂等记录节点当前状态：与库里最后一次记录的状态不同才写入一条翻转事件。
// 返回上一次记录的状态（可能是空字符串，表示基线）以及本次是否真的写入了新事件。
func (s *Store) RecordTopologyState(ctx context.Context, clusterID, nodeID, nodeName, status string) (prev string, changed bool, err error) {
	if !isUUID(clusterID) {
		return "", false, ErrNotFound
	}
	err = s.Pool.QueryRow(ctx, `
		WITH last AS (
			SELECT to_status FROM topology_events
			WHERE cluster_id=$1 AND node_id=$2
			ORDER BY at DESC, id DESC LIMIT 1
		), ins AS (
			INSERT INTO topology_events(cluster_id, node_id, node_name, from_status, to_status)
			SELECT $1, $2, $3, COALESCE((SELECT to_status FROM last), ''), $4
			WHERE NOT EXISTS (SELECT 1 FROM last WHERE to_status = $4)
			RETURNING from_status
		)
		SELECT COALESCE((SELECT from_status FROM ins), (SELECT to_status FROM last), ''),
		       EXISTS(SELECT 1 FROM ins)`,
		clusterID, nodeID, nodeName, status).Scan(&prev, &changed)
	return prev, changed, err
}

// ListTopologyEvents 返回集群在 since 之后的翻转事件（按时间倒序），用于计算翻转次数与历史列表。
func (s *Store) ListTopologyEvents(ctx context.Context, clusterID string, since time.Time, limit int) ([]TopologyEvent, error) {
	if !isUUID(clusterID) {
		return nil, ErrNotFound
	}
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, node_id, node_name, from_status, to_status, at
		FROM topology_events
		WHERE cluster_id=$1 AND at >= $2
		ORDER BY at DESC, id DESC LIMIT $3`, clusterID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TopologyEvent{}
	for rows.Next() {
		ev := TopologyEvent{}
		if err := rows.Scan(&ev.ID, &ev.NodeID, &ev.NodeName, &ev.From, &ev.To, &ev.At); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
