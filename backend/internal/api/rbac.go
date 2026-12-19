package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

// ---------- 权限目录 ----------

type Permission struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Group       string `json:"group"`
	GroupLabel  string `json:"groupLabel"`
	Description string `json:"description"`
}

var permissionCatalog = []Permission{
	// 集群管理
	{"clusters:view", "查看集群", "clusters", "集群管理", "可见「集群管理」入口与集群列表（按集群范围过滤）"},
	{"clusters:manage", "管理集群", "clusters", "集群管理", "接入、编辑、删除集群与检测连通性"},
	// 集群控制台
	{"k8s:view", "查看集群资源", "k8s", "集群控制台", "查看节点、工作负载、配置、事件、日志等只读内容"},
	{"k8s:operate", "变更集群资源", "k8s", "集群控制台", "编辑 YAML、伸缩、重启、删除、创建资源等写操作"},
	{"k8s:exec", "容器终端", "k8s", "集群控制台", "打开 Pod 终端（exec）"},
	// Ansible
	{"ssh:terminal", "SSH 终端", "ansible", "主机与自动化", "在已启用主机上使用平台凭据打开交互式 Shell"},
	{"ssh:read", "浏览与下载", "ansible", "主机与自动化", "通过 SFTP 浏览目录、下载文件"},
	{"ssh:write", "上传与管理文件", "ansible", "主机与自动化", "通过 SFTP 上传、新建目录、重命名和删除单项"},
	{"ansible:view", "查看 Ansible", "ansible", "Ansible 自动化", "可见「Ansible」入口，查看执行中心、主机、剧本与凭据"},
	{"ansible:manage", "管理 Ansible 资源", "ansible", "Ansible 自动化", "新建/编辑/删除主机、剧本、凭据，批量导入导出主机与语法校验"},
	{"ansible:run", "执行与取消任务", "ansible", "Ansible 自动化", "新建执行（预演/正式）与取消正在执行的队列任务"},
	// 告警
	{"alerts:view", "查看告警", "alerts", "告警中心", "可见「告警中心」入口，查看告警与转发日志"},
	{"alerts:manage", "管理告警规则与通知", "alerts", "告警中心", "管理发送策略、通知组和转发目标，配置指标告警还需数据查询权限"},
	// 可视化大盘
	{"dashboards:view", "查看可视化大盘", "dashboards", "可视化大盘", "可见「可视化大盘」入口，查看、导出看板与 Grafana 实例"},
	{"dashboards:manage", "管理大盘与 Grafana", "dashboards", "可视化大盘", "导入/编辑/删除看板，管理 Grafana 实例"},
	// 数据
	{"datasources:view", "查看数据源", "datasources", "数据源与查询", "可见「数据源」入口，查看数据源列表"},
	{"datasources:manage", "管理数据源", "datasources", "数据源与查询", "新建/编辑/删除/测试数据源"},
	{"query:view", "数据查询", "datasources", "数据源与查询", "执行 PromQL 查询、指标探索及已接入 Elasticsearch / Loki 数据源的日志查询与导出"},
	// 系统
	{"users:manage", "用户与系统设置", "system", "系统管理", "管理平台用户、角色、权限、集群范围与系统设置（如告警保留天数）"},
	{"audit:view", "查看审计日志", "system", "系统管理", "查看与导出平台审计日志"},
}

var permissionKeys = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range permissionCatalog {
		m[p.Key] = true
	}
	return m
}()

// 写权限自动蕴含对应的查看权限，避免角色只勾写操作时看不到页面。
var permImplies = map[string][]string{
	"clusters:manage":    {"clusters:view"},
	"k8s:operate":        {"k8s:view"},
	"k8s:exec":           {"k8s:view"},
	"ssh:terminal":       {"ansible:view"},
	"ssh:read":           {"ansible:view"},
	"ssh:write":          {"ssh:read"},
	"ansible:manage":     {"ansible:view"},
	"ansible:run":        {"ansible:view"},
	"alerts:manage":      {"alerts:view"},
	"dashboards:manage":  {"dashboards:view"},
	"datasources:manage": {"datasources:view"},
}

type permissionGroup struct {
	Group      string       `json:"group"`
	GroupLabel string       `json:"groupLabel"`
	Items      []Permission `json:"items"`
}

func listPermissions(c *gin.Context) {
	var out []permissionGroup
	idx := map[string]int{}
	for _, p := range permissionCatalog {
		i, ok := idx[p.Group]
		if !ok {
			i = len(out)
			idx[p.Group] = i
			out = append(out, permissionGroup{Group: p.Group, GroupLabel: p.GroupLabel})
		}
		out[i].Items = append(out[i].Items, p)
	}
	OK(c, out)
}

// ---------- 当前登录主体 ----------

type Principal struct {
	UserID        string
	Username      string
	RoleID        string
	RoleName      string
	Builtin       bool
	Perms         map[string]bool
	ClusterScope  string
	ClusterIDs    map[string]bool
	ClusterIDList []string
}

func buildPrincipal(ua *store.UserAccess) *Principal {
	p := &Principal{
		UserID:       ua.ID,
		Username:     ua.Username,
		RoleID:       ua.RoleID,
		RoleName:     ua.RoleName,
		Builtin:      ua.Role.Builtin,
		Perms:        map[string]bool{},
		ClusterScope: ua.Role.ClusterScope,
		ClusterIDs:   map[string]bool{},
	}
	all := false
	for _, k := range ua.Role.Permissions {
		if k == "*" {
			all = true
			break
		}
		if permissionKeys[k] {
			p.Perms[k] = true
		}
	}
	if all {
		for k := range permissionKeys {
			p.Perms[k] = true
		}
	}
	// 隐式蕴含（可迭代收敛）
	for changed := true; changed; {
		changed = false
		for k := range p.Perms {
			for _, implied := range permImplies[k] {
				if !p.Perms[implied] {
					p.Perms[implied] = true
					changed = true
				}
			}
		}
	}
	for _, id := range ua.Role.ClusterIDs {
		p.ClusterIDs[id] = true
	}
	p.ClusterIDList = append([]string{}, ua.Role.ClusterIDs...)
	return p
}

func (p *Principal) Can(perm string) bool {
	if p == nil {
		return false
	}
	return p.Perms[perm]
}

func (p *Principal) CanAny(perms ...string) bool {
	for _, k := range perms {
		if p.Can(k) {
			return true
		}
	}
	return false
}

func (p *Principal) Effective() []string {
	out := make([]string, 0, len(p.Perms))
	for _, def := range permissionCatalog {
		if p.Perms[def.Key] {
			out = append(out, def.Key)
		}
	}
	return out
}

func (p *Principal) ClusterAllowed(id string) bool {
	if p == nil {
		return false
	}
	if p.ClusterScope != "selected" {
		return true
	}
	return p.ClusterIDs[id]
}

func principalOf(c *gin.Context) *Principal {
	v, _ := c.Get("principal")
	p, _ := v.(*Principal)
	return p
}

// perm 要求具备任一给定权限，否则写审计并以 403 拒绝。
func (s *Server) perm(keys ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !principalOf(c).CanAny(keys...) {
			s.deny(c, keys...)
			return
		}
		c.Next()
	}
}

// requireCluster 校验 :id 在角色可见的集群范围内。
func (s *Server) requireCluster() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !principalOf(c).ClusterAllowed(c.Param("id")) {
			s.denyCluster(c)
			return
		}
		c.Next()
	}
}

func (s *Server) deny(c *gin.Context, keys ...string) {
	c.Set("audit_action", "permission.denied")
	c.Set("audit_module", "system")
	c.Set("audit_target_type", "permission")
	c.Set("audit_target_name", strings.Join(keys, ","))
	c.Set("audit_detail", map[string]any{"required": keys, "path": c.Request.URL.Path})
	Fail(c, http.StatusForbidden, "无权限执行此操作（需要权限："+strings.Join(keys, " 或 ")+"）")
}

func (s *Server) denyCluster(c *gin.Context) {
	c.Set("audit_action", "permission.denied")
	c.Set("audit_module", "system")
	c.Set("audit_target_type", "cluster")
	c.Set("audit_target_id", c.Param("id"))
	c.Set("audit_detail", map[string]any{"reason": "集群不在当前角色的集群范围内", "path": c.Request.URL.Path})
	Fail(c, http.StatusForbidden, "无权访问该集群（不在当前角色的集群范围内）")
}

// k8sGuard 集中校验集群范围内置与集群控制台权限：exec 需 k8s:exec，读需 k8s:view，其它写操作需 k8s:operate。
func (s *Server) k8sGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := principalOf(c)
		if !p.ClusterAllowed(c.Param("id")) {
			s.denyCluster(c)
			return
		}
		full := c.FullPath()
		switch {
		case strings.HasSuffix(full, "/exec"):
			if !p.Can("k8s:exec") {
				s.deny(c, "k8s:exec")
				return
			}
		case c.Request.Method == http.MethodGet:
			if !p.Can("k8s:view") {
				s.deny(c, "k8s:view")
				return
			}
		default:
			if !p.Can("k8s:operate") {
				s.deny(c, "k8s:operate")
				return
			}
		}
		c.Next()
	}
}

// ---------- 用户管理 ----------

func (s *Server) listUsers(c *gin.Context) {
	items, err := s.store.ListUsers(c.Request.Context())
	if err != nil {
		Fail(c, 500, "查询用户失败")
		return
	}
	OK(c, items)
}

type createUserReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	RoleID   string `json:"roleId"`
}

func (s *Server) createUser(c *gin.Context) {
	var req createUserReq
	if !bindJSON(c, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if len(req.Username) < 3 || len(req.Username) > 32 {
		Fail(c, 400, "用户名长度需为 3–32 个字符")
		return
	}
	for _, ch := range req.Username {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '.' || ch == '_' || ch == '-') {
			Fail(c, 400, "用户名仅支持字母、数字、点、下划线与短横线")
			return
		}
	}
	if len(req.Password) < 8 {
		Fail(c, 400, "初始密码至少 8 位")
		return
	}
	if req.RoleID == "" {
		Fail(c, 400, "请选择角色")
		return
	}
	if _, err := s.store.GetRole(c.Request.Context(), req.RoleID); err != nil {
		Fail(c, 400, "角色不存在")
		return
	}
	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		Fail(c, 500, "密码加密失败")
		return
	}
	u, err := s.store.CreateUserWithRole(c.Request.Context(), req.Username, hash, req.RoleID)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "用户名已存在")
			return
		}
		Fail(c, 500, "创建用户失败")
		return
	}
	c.Set("audit_target_type", "user")
	c.Set("audit_target_id", u.ID)
	c.Set("audit_target_name", u.Username)
	c.Set("audit_detail", map[string]any{"roleId": u.RoleID, "roleName": u.RoleName})
	OK(c, u)
}

type updateUserReq struct {
	RoleID   *string `json:"roleId"`
	Disabled *bool   `json:"disabled"`
	Password *string `json:"password"`
}

func (s *Server) updateUser(c *gin.Context) {
	var req updateUserReq
	if !bindJSON(c, &req) {
		return
	}
	ctx := c.Request.Context()
	target, err := s.store.GetUserAccess(ctx, c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	p := principalOf(c)
	self := p.UserID == target.ID
	var roleID string
	newRoleName := target.RoleName
	newBuiltinAdmin := target.RoleName == "admin" && target.Role.Builtin
	if req.RoleID != nil && *req.RoleID != "" && *req.RoleID != target.RoleID {
		if self {
			Fail(c, 400, "不能修改自己的角色")
			return
		}
		role, err := s.store.GetRole(ctx, *req.RoleID)
		if err != nil {
			Fail(c, 400, "角色不存在")
			return
		}
		roleID = role.ID
		newRoleName = role.Name
		newBuiltinAdmin = role.Name == "admin" && role.Builtin
	}
	var disabled *bool
	if req.Disabled != nil && *req.Disabled != target.Disabled {
		if self && *req.Disabled {
			Fail(c, 400, "不能禁用当前登录账号")
			return
		}
		disabled = req.Disabled
	}
	var hash *string
	if req.Password != nil && *req.Password != "" {
		if len(*req.Password) < 8 {
			Fail(c, 400, "新密码至少 8 位")
			return
		}
		h, err := crypto.HashPassword(*req.Password)
		if err != nil {
			Fail(c, 500, "密码加密失败")
			return
		}
		hash = &h
	}
	wasActiveAdmin := target.RoleName == "admin" && target.Role.Builtin && !target.Disabled
	willBeActiveAdmin := newBuiltinAdmin && !(disabled != nil && *disabled) && !(disabled == nil && target.Disabled)
	if wasActiveAdmin && !willBeActiveAdmin {
		n, err := s.store.CountActiveAdminsExcept(ctx, target.ID)
		if err != nil || n == 0 {
			Fail(c, 400, "至少保留一个启用中的管理员账号")
			return
		}
	}
	u, err := s.store.UpdateUser(ctx, target.ID, roleID, disabled, hash)
	if err != nil {
		failErr(c, err)
		return
	}
	u.RoleName = newRoleName
	c.Set("audit_target_type", "user")
	c.Set("audit_target_id", u.ID)
	c.Set("audit_target_name", u.Username)
	detail := map[string]any{}
	if roleID != "" {
		detail["role"] = newRoleName
	}
	if disabled != nil {
		detail["disabled"] = *disabled
	}
	if hash != nil {
		detail["passwordReset"] = true
	}
	c.Set("audit_detail", detail)
	OK(c, u)
}

func (s *Server) deleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	p := principalOf(c)
	target, err := s.store.GetUserAccess(ctx, c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	if target.ID == p.UserID {
		Fail(c, 400, "不能删除当前登录账号")
		return
	}
	if target.RoleName == "admin" && target.Role.Builtin && !target.Disabled {
		n, err := s.store.CountActiveAdminsExcept(ctx, target.ID)
		if err != nil || n == 0 {
			Fail(c, 400, "至少保留一个启用中的管理员账号")
			return
		}
	}
	if err := s.store.DeleteUser(ctx, target.ID); err != nil {
		failErr(c, err)
		return
	}
	c.Set("audit_target_type", "user")
	c.Set("audit_target_id", target.ID)
	c.Set("audit_target_name", target.Username)
	OK(c, gin.H{"ok": true})
}

// ---------- 角色管理 ----------

func (s *Server) listRoles(c *gin.Context) {
	items, err := s.store.ListRoles(c.Request.Context())
	if err != nil {
		Fail(c, 500, "查询角色失败")
		return
	}
	OK(c, items)
}

type roleReq struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Permissions  []string `json:"permissions"`
	ClusterScope string   `json:"clusterScope"`
	ClusterIDs   []string `json:"clusterIds"`
}

func (s *Server) normalizeRole(c *gin.Context, req *roleReq, allowWildcard bool) (*store.Role, bool) {
	r := &store.Role{
		Name:         strings.TrimSpace(req.Name),
		Description:  strings.TrimSpace(req.Description),
		Permissions:  []string{},
		ClusterScope: "all",
		ClusterIDs:   []string{},
	}
	if len(r.Name) < 2 || len(r.Name) > 32 {
		Fail(c, 400, "角色名称长度需为 2–32 个字符")
		return nil, false
	}
	if len(r.Description) > 200 {
		Fail(c, 400, "角色描述不能超过 200 个字符")
		return nil, false
	}
	seen := map[string]bool{}
	for _, k := range req.Permissions {
		k = strings.TrimSpace(k)
		if k == "*" && allowWildcard {
			seen[k] = true
			continue
		}
		if !permissionKeys[k] {
			Fail(c, 400, "未知权限点："+k)
			return nil, false
		}
		if !seen[k] {
			seen[k] = true
			r.Permissions = append(r.Permissions, k)
		}
	}
	if len(r.Permissions) == 0 {
		Fail(c, 400, "请至少勾选一个权限")
		return nil, false
	}
	if req.ClusterScope == "selected" {
		if len(req.ClusterIDs) == 0 {
			Fail(c, 400, "集群范围为「指定集群」时请至少选择一个集群")
			return nil, false
		}
		r.ClusterScope = "selected"
		ids := map[string]bool{}
		for _, id := range req.ClusterIDs {
			if ids[id] {
				continue
			}
			if _, err := s.store.GetCluster(c.Request.Context(), id); err != nil {
				Fail(c, 400, "所选集群不存在："+id)
				return nil, false
			}
			ids[id] = true
			r.ClusterIDs = append(r.ClusterIDs, id)
		}
	}
	return r, true
}

func (s *Server) createRole(c *gin.Context) {
	var req roleReq
	if !bindJSON(c, &req) {
		return
	}
	r, ok := s.normalizeRole(c, &req, false)
	if !ok {
		return
	}
	created, err := s.store.CreateRole(c.Request.Context(), r)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "角色名称已存在")
			return
		}
		Fail(c, 500, "创建角色失败")
		return
	}
	c.Set("audit_target_type", "role")
	c.Set("audit_target_id", created.ID)
	c.Set("audit_target_name", created.Name)
	c.Set("audit_detail", map[string]any{"permissions": created.Permissions, "clusterScope": created.ClusterScope, "clusterCount": len(created.ClusterIDs)})
	OK(c, created)
}

func (s *Server) updateRole(c *gin.Context) {
	existing, err := s.store.GetRole(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	if existing.Builtin {
		Fail(c, 400, "内置角色不可修改")
		return
	}
	var req roleReq
	if !bindJSON(c, &req) {
		return
	}
	r, ok := s.normalizeRole(c, &req, false)
	if !ok {
		return
	}
	r.ID = existing.ID
	updated, err := s.store.UpdateRole(c.Request.Context(), r)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "角色名称已存在")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			Fail(c, 404, "角色不存在")
			return
		}
		Fail(c, 500, "更新角色失败")
		return
	}
	c.Set("audit_target_type", "role")
	c.Set("audit_target_id", updated.ID)
	c.Set("audit_target_name", updated.Name)
	c.Set("audit_detail", map[string]any{"permissions": updated.Permissions, "clusterScope": updated.ClusterScope, "clusterCount": len(updated.ClusterIDs)})
	OK(c, updated)
}

func (s *Server) deleteRole(c *gin.Context) {
	err := s.store.DeleteRole(c.Request.Context(), c.Param("id"))
	switch {
	case err == nil:
		c.Set("audit_target_type", "role")
		c.Set("audit_target_id", c.Param("id"))
		OK(c, gin.H{"ok": true})
	case errors.Is(err, store.ErrRoleBuiltin):
		Fail(c, 400, "内置角色不可删除")
	case errors.Is(err, store.ErrRoleInUse):
		Fail(c, 409, "仍有用户使用该角色，无法删除")
	case errors.Is(err, store.ErrNotFound):
		Fail(c, 404, "角色不存在")
	default:
		Fail(c, 500, "删除角色失败")
	}
}
