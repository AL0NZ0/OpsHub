package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/crypto"
	"opshub/internal/jump"
	"opshub/internal/kube"
	"opshub/internal/store"
)

func (s *Server) listClusters(c *gin.Context) {
	list, err := s.store.ListClusters(c.Request.Context())
	if err != nil {
		Fail(c, 500, "查询集群失败: "+err.Error())
		return
	}
	if p := principalOf(c); p != nil && p.ClusterScope == "selected" {
		visible := []*store.Cluster{}
		for _, cl := range list {
			if p.ClusterAllowed(cl.ID) {
				visible = append(visible, cl)
			}
		}
		list = visible
	}
	OK(c, list)
}

func (s *Server) getCluster(c *gin.Context) {
	cl, err := s.store.GetCluster(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, cl)
}

type clusterReq struct {
	Name       string `json:"name"`
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
	Note       string `json:"note"`
	// 跳板机（可选）：apiserver 不可直连时，先连到这台主机再转发。
	JumpHostID       string `json:"jumpHostId"`
	JumpCredentialID string `json:"jumpCredentialId"`
}

// jumpDial 为导入时的连通性校验准备跳板通道；未配置跳板机时返回 nil 表示直连。
func (s *Server) jumpDial(c *gin.Context, hostID, credID string) (func(context.Context, string, string) (net.Conn, error), error) {
	if strings.TrimSpace(hostID) == "" {
		return nil, nil
	}
	hops, err := jump.Resolve(c.Request.Context(), s.store, &hostID, optionalID(credID))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return s.jump.Dial(ctx, hops, address)
	}, nil
}

func optionalID(v string) *string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return &v
}

// jumpDependencyMessage 说明这台主机还在给谁当跳板，给出可操作的解绑提示。
func jumpDependencyMessage(hosts, clusters []string) string {
	var parts []string
	if len(hosts) > 0 {
		parts = append(parts, fmt.Sprintf("%d 台主机（%s）", len(hosts), joinLimited(hosts, 3)))
	}
	if len(clusters) > 0 {
		parts = append(parts, fmt.Sprintf("%d 个集群（%s）", len(clusters), joinLimited(clusters, 3)))
	}
	return "这台主机仍在为 " + strings.Join(parts, "、") + " 提供跳板，请先解除这些依赖再删除"
}

func joinLimited(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, "、")
	}
	return strings.Join(items[:max], "、") + fmt.Sprintf(" 等 %d 项", len(items))
}

// sameID 比较两个可选 ID 是否等价（都为 nil/空视为相同）。
func sameID(a, b *string) bool {
	av, bv := "", ""
	if a != nil {
		av = *a
	}
	if b != nil {
		bv = *b
	}
	return av == bv
}

// validateJump 校验跳板配置本身是否合法：主机存在、凭据存在、不形成环路。
func (s *Server) validateJump(ctx context.Context, selfID string, hostID, credID *string) error {
	if hostID == nil || *hostID == "" {
		return nil
	}
	hosts, err := s.store.Hosts(ctx, []string{*hostID})
	if err != nil {
		return err
	}
	if len(hosts) != 1 {
		return errors.New("所选跳板机不存在，请刷新主机清单")
	}
	if !hosts[0].Enabled {
		return errors.New("所选跳板机已停用，请先在主机清单中启用")
	}
	if credID != nil && *credID != "" {
		if _, err := s.store.Credential(ctx, *credID); err != nil {
			return errors.New("所选跳板凭据不存在，请重新选择")
		}
	}
	cycle, err := s.store.WouldCycle(ctx, selfID, hostID)
	if err != nil {
		return err
	}
	if cycle {
		return errors.New("跳板配置形成环路：这台机器的跳板链最终又回到了自己，请换一台跳板机")
	}
	return nil
}

func (s *Server) createCluster(c *gin.Context) {
	var req clusterReq
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		Fail(c, 400, "集群名称必填")
		return
	}
	if strings.TrimSpace(req.Kubeconfig) == "" {
		Fail(c, 400, "kubeconfig 内容必填")
		return
	}
	raw := []byte(req.Kubeconfig)
	jumpHostID, jumpCredID := optionalID(req.JumpHostID), optionalID(req.JumpCredentialID)
	if err := s.validateJump(c.Request.Context(), "", jumpHostID, jumpCredID); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	dial, err := s.jumpDial(c, req.JumpHostID, req.JumpCredentialID)
	if err != nil {
		Fail(c, 400, "跳板机配置不可用："+err.Error())
		return
	}
	info, ctxName, err := kube.Validate(c.Request.Context(), raw, strings.TrimSpace(req.Context), dial)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	enc, err := s.box.Encrypt(raw)
	if err != nil {
		Fail(c, 500, "加密 kubeconfig 失败")
		return
	}
	now := timeNow()
	cl := &store.Cluster{
		Name: req.Name, Server: info.Server, Version: info.Version, Status: "online", NodeCount: info.NodeCount,
		Note: req.Note, CurrentContext: ctxName, KubeconfigEnc: enc, KubeconfigFP: crypto.Fingerprint(raw), LastSeenAt: &now,
		JumpHostID: jumpHostID, JumpCredentialID: jumpCredID,
	}
	created, err := s.store.CreateCluster(c.Request.Context(), cl)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "集群名称已存在")
			return
		}
		Fail(c, 500, "保存集群失败: "+err.Error())
		return
	}
	OK(c, created)
}

func (s *Server) updateCluster(c *gin.Context) {
	cl, err := s.store.GetCluster(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	var req clusterReq
	if !bindJSON(c, &req) {
		return
	}
	if n := strings.TrimSpace(req.Name); n != "" {
		cl.Name = n
	}
	cl.Note = req.Note
	// 跳板配置单独提交时也要生效（例如集群先接入、后续才补跳板机）。
	jumpHostID, jumpCredID := optionalID(req.JumpHostID), optionalID(req.JumpCredentialID)
	jumpChanged := !sameID(cl.JumpHostID, jumpHostID) || !sameID(cl.JumpCredentialID, jumpCredID)
	if req.JumpHostID != "" || jumpChanged {
		if err := s.validateJump(c.Request.Context(), "", jumpHostID, jumpCredID); err != nil {
			Fail(c, 400, err.Error())
			return
		}
		cl.JumpHostID, cl.JumpCredentialID = jumpHostID, jumpCredID
	}
	if strings.TrimSpace(req.Kubeconfig) != "" || jumpChanged {
		// 换 kubeconfig 或换跳板都必须重新验证：新链路上未必真能通。
		raw := []byte(req.Kubeconfig)
		if strings.TrimSpace(req.Kubeconfig) == "" {
			decrypted, err := s.box.Decrypt(cl.KubeconfigEnc)
			if err != nil {
				Fail(c, 500, "读取已保存的 kubeconfig 失败")
				return
			}
			raw = decrypted
		}
		dial, err := s.jumpDial(c, req.JumpHostID, req.JumpCredentialID)
		if err != nil {
			Fail(c, 400, "跳板机配置不可用："+err.Error())
			return
		}
		info, ctxName, err := kube.Validate(c.Request.Context(), raw, strings.TrimSpace(req.Context), dial)
		if err != nil {
			Fail(c, 400, err.Error())
			return
		}
		enc, err := s.box.Encrypt(raw)
		if err != nil {
			Fail(c, 500, "加密 kubeconfig 失败")
			return
		}
		now := timeNow()
		cl.Server, cl.Version, cl.Status, cl.NodeCount = info.Server, info.Version, "online", info.NodeCount
		cl.CurrentContext, cl.KubeconfigEnc, cl.KubeconfigFP, cl.LastSeenAt = ctxName, enc, crypto.Fingerprint(raw), &now
	}
	updated, err := s.store.UpdateCluster(c.Request.Context(), cl)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "集群名称已存在")
			return
		}
		Fail(c, 500, "更新集群失败: "+err.Error())
		return
	}
	s.kube.Invalidate(cl.ID)
	OK(c, updated)
}

func (s *Server) deleteCluster(c *gin.Context) {
	id := c.Param("id")
	if err := s.store.DeleteCluster(c.Request.Context(), id); err != nil {
		failErr(c, err)
		return
	}
	s.kube.Invalidate(id)
	OK(c, gin.H{"ok": true})
}

func (s *Server) checkCluster(c *gin.Context) {
	cl, err := s.store.GetCluster(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	if err := s.kube.Refresh(c.Request.Context(), cl); err != nil {
		failErr(c, err)
		return
	}
	latest, err := s.store.GetCluster(c.Request.Context(), cl.ID)
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, latest)
}
