package api

import (
	"context"
	"net"

	"opshub/internal/jump"
	"opshub/internal/store"
)

// clusterTunnel 返回「经跳板机访问该集群 apiserver」的拨号工厂。
//
// 跳板链路在每次拨号时按需建立：client-go 的连接池会复用 TCP 连接，
// 因此不会每条 API 请求都重新爬一遍跳板；链路断开后下次拨号会自动重建。
func (s *Server) clusterTunnel(ctx context.Context, cl *store.Cluster) (func(context.Context, string, string) (net.Conn, error), error) {
	hops, err := jump.Resolve(ctx, s.store, cl.JumpHostID, cl.JumpCredentialID)
	if err != nil {
		return nil, err
	}
	return func(dctx context.Context, network, address string) (net.Conn, error) {
		return s.jump.Dial(dctx, hops, address)
	}, nil
}