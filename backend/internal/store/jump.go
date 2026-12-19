package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// 跳板链最大深度。跳板本身是主机清单里的普通主机，可以继续指向下一跳，
// 但链路过长既难排查也会累积延迟，这里直接限定为 8 跳。
const MaxJumpDepth = 8

var (
	// ErrJumpCycle 表示跳板链形成了环（A 经 B、B 又经 A）。
	ErrJumpCycle = errors.New("跳板链形成环")
	// ErrJumpTooDeep 表示跳板链超过了 MaxJumpDepth。
	ErrJumpTooDeep = errors.New("跳板链过长")
)

// JumpChain 从 targetJumpHostID 开始向「下一跳」递归，返回按连接顺序排列的跳板机：
// 第 0 项最靠近平台（需要平台直接连接），最后一项紧邻目标。
//
// 返回的每一跳都带着自己的 JumpHostID，调用方可据此串联。目标自身不在返回列表里。
func (s *Store) JumpChain(ctx context.Context, targetJumpHostID *string) ([]Host, error) {
	if targetJumpHostID == nil || *targetJumpHostID == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var chain []Host
	next := *targetJumpHostID
	for {
		if seen[next] {
			return nil, fmt.Errorf("%w：同一台主机在链路上出现了两次，请检查跳板配置", ErrJumpCycle)
		}
		if len(chain) >= MaxJumpDepth {
			return nil, fmt.Errorf("%w：最多支持 %d 跳，请缩短链路", ErrJumpTooDeep, MaxJumpDepth)
		}
		seen[next] = true
		hosts, err := s.Hosts(ctx, []string{next})
		if err != nil {
			return nil, err
		}
		if len(hosts) != 1 {
			return nil, ErrNotFound
		}
		h := hosts[0]
		if !h.Enabled {
			return nil, fmt.Errorf("跳板机 %s 已停用，请先在主机清单中启用", h.Name)
		}
		// 后插入的靠前，最终反转成「平台 → 最外层 → … → 目标」的顺序。
		chain = append(chain, h)
		if h.JumpHostID == nil || *h.JumpHostID == "" {
			break
		}
		next = *h.JumpHostID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

// WouldCycle 判断把 hostID 的跳板指向 jumpHostID 是否会形成环。
// 保存主机/集群配置前调用，避免把错误配置写进库再在连接时才发现。
func (s *Store) WouldCycle(ctx context.Context, hostID string, jumpHostID *string) (bool, error) {
	if jumpHostID == nil || *jumpHostID == "" {
		return false, nil
	}
	// 自己指向自己。
	if hostID != "" && *jumpHostID == hostID {
		return true, nil
	}
	// 沿着新跳板的链路往上走，若回到 hostID 就成环。
	seen := map[string]bool{}
	next := *jumpHostID
	for depth := 0; depth < MaxJumpDepth+1; depth++ {
		if hostID != "" && next == hostID {
			return true, nil
		}
		if seen[next] {
			return true, nil
		}
		seen[next] = true
		hosts, err := s.Hosts(ctx, []string{next})
		if err != nil {
			return false, err
		}
		if len(hosts) != 1 {
			// 跳板不存在由保存时的存在性校验负责，这里不重复报错。
			return false, nil
		}
		if hosts[0].JumpHostID == nil || *hosts[0].JumpHostID == "" {
			return false, nil
		}
		next = *hosts[0].JumpHostID
	}
	return true, nil
}

// JumpUsers 列出把 hostID 当作跳板机的目标：主机与集群。
// 删除主机前调用，避免静默破坏依赖它的连接配置。
func (s *Store) JumpUsers(ctx context.Context, hostID string) (hosts []string, clusters []string, err error) {
	rows, err := s.Pool.Query(ctx, `SELECT name FROM ansible_hosts WHERE jump_host_id=$1 AND id<>$1 ORDER BY name`, hostID)
	if err != nil {
		return nil, nil, err
	}
	hosts, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT name FROM clusters WHERE jump_host_id=$1 ORDER BY name`, hostID)
	if err != nil {
		return nil, nil, err
	}
	clusters, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return hosts, clusters, err
}