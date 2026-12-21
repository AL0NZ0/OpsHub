package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/ansible"
	"opshub/internal/store"
)

func (s *Server) registerAnsible(protected *gin.RouterGroup) {
	syntaxSlots := make(chan struct{}, 2)
	g := protected.Group("")
	importPath := g.BasePath() + "/ansible/hosts/import"
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		header := c.GetHeader("Authorization")
		if c.Request.Method != "GET" && (!strings.HasPrefix(header, "Bearer ") || strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")) == "") {
			Fail(c, 403, "请使用平台登录令牌操作")
			return
		}
		limit := int64(1 << 20)
		if c.Request.Method == http.MethodPost && c.FullPath() == importPath {
			limit = 12 << 20
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	})
	g.GET("/credentials", s.perm("ansible:view"), func(c *gin.Context) {
		items, err := s.store.Credentials(c.Request.Context())
		automationResult(c, items, err)
	})
	g.POST("/credentials", s.perm("ansible:manage"), s.saveCredential)
	g.PUT("/credentials/:id", s.perm("ansible:manage"), s.saveCredential)

	a := g.Group("/ansible")
	a.GET("/runtime", s.perm("ansible:view"), func(c *gin.Context) {
		r := s.Automation.Runner
		OK(c, gin.H{"available": r.Binary != "", "knownHosts": r.HasKnownHosts()})
	})
	a.GET("/hosts", s.perm("ansible:view"), func(c *gin.Context) {
		items, err := s.store.Hosts(c.Request.Context(), nil)
		automationResult(c, items, err)
	})
	a.POST("/hosts", s.perm("ansible:manage"), s.saveHost)
	a.POST("/hosts/import", s.perm("ansible:manage"), s.importHosts)
	a.PUT("/hosts/:id", s.perm("ansible:manage"), s.saveHost)
	a.GET("/playbooks", s.perm("ansible:view"), func(c *gin.Context) {
		items, err := s.store.Playbooks(c.Request.Context())
		automationResult(c, items, err)
	})
	a.GET("/playbooks/:id", s.perm("ansible:view"), func(c *gin.Context) {
		item, err := s.store.Playbook(c.Request.Context(), c.Param("id"))
		automationResult(c, item, err)
	})
	a.POST("/playbooks", s.perm("ansible:manage"), s.savePlaybook)
	a.PUT("/playbooks/:id", s.perm("ansible:manage"), s.savePlaybook)
	a.POST("/syntax", s.perm("ansible:view"), func(c *gin.Context) {
		select {
		case syntaxSlots <- struct{}{}:
			defer func() { <-syntaxSlots }()
			s.syntaxCheck(c)
		default:
			Fail(c, 429, "语法校验繁忙，请稍后重试")
		}
	})
	for _, kind := range []string{"credentials", "hosts", "playbooks"} {
		routes := a
		if kind == "credentials" {
			routes = g
		}
		routes.DELETE("/"+kind+"/:id", s.perm("ansible:manage"), func(c *gin.Context) {
			version, _ := strconv.Atoi(c.Query("version"))
			// 删除跳板机前先看它还在为谁服务：静默删掉会让那些目标机/集群连不上，
			// 且错误要到下次连接才暴露，所以在这里直接拦下来并说明依赖方。
			if kind == "hosts" {
				users, clusters, err := s.store.JumpUsers(c.Request.Context(), c.Param("id"))
				if err != nil {
					failErr(c, err)
					return
				}
				if len(users) > 0 || len(clusters) > 0 {
					Fail(c, 409, jumpDependencyMessage(users, clusters))
					return
				}
			}
			err := s.store.DeleteAutomationItem(c.Request.Context(), kind, c.Param("id"), version)
			automationResult(c, true, err)
		})
	}
	a.GET("/jobs", s.perm("ansible:view"), s.jobs)
	a.POST("/jobs", s.perm("ansible:run"), s.startJob)
	a.GET("/jobs/:id", s.perm("ansible:view"), func(c *gin.Context) {
		id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
		job, err := s.store.Job(c.Request.Context(), id)
		automationResult(c, job, err)
	})
	a.POST("/jobs/:id/cancel", s.perm("ansible:run"), func(c *gin.Context) {
		id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
		ok, err := s.Automation.Cancel(id)
		if err != nil {
			Fail(c, 503, "无法确认停止请求，请刷新任务状态后重试")
			return
		}
		if !ok {
			Fail(c, 409, "任务不存在或已结束")
			return
		}
		OK(c, true)
	})
}

// 数据库错误可能包含用户输入，不直接回传。
func automationResult(c *gin.Context, v any, err error) {
	var db *pgconn.PgError
	switch {
	case err == nil:
		OK(c, v)
	case errors.Is(err, pgx.ErrNoRows):
		Fail(c, 409, "数据已被修改或删除，请刷新后重试")
	case errors.Is(err, store.ErrQueueFull):
		Fail(c, 429, err.Error())
	case errors.Is(err, ansible.ErrUnavailable):
		Fail(c, 503, err.Error())
	case errors.As(err, &db) && db.Code == "23505":
		Fail(c, 409, "名称或主机地址与端口组合已存在")
	case errors.As(err, &db) && strings.HasPrefix(db.Code, "22"):
		Fail(c, 400, "请检查输入内容和资源 ID")
	default:
		log.Printf("自动化平台操作失败 %s (%T)", c.FullPath(), err)
		Fail(c, 500, "操作失败，请检查服务状态")
	}
}

func (s *Server) saveCredential(c *gin.Context) {
	var input struct {
		store.Credential
		Secret     string `json:"secret"`
		Passphrase string `json:"passphrase"`
	}
	if c.ShouldBindJSON(&input) != nil {
		Fail(c, 400, "凭据格式错误")
		return
	}
	v := input.Credential
	v.ID = c.Param("id")
	v.Name = strings.TrimSpace(v.Name)

	plain, err := ansible.ValidateCredential(v, input.Secret, input.Passphrase)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	var encrypted []byte
	if len(plain) != 0 {
		encrypted, err = s.box.Encrypt(plain)
		clear(plain)
		if err != nil {
			Fail(c, 500, "凭据加密失败")
			return
		}
	}
	item, err := s.store.SaveCredential(c.Request.Context(), v, encrypted)
	automationResult(c, item, err)
}

// 逐条解码，避免在校验条数前为超长 JSON 数组分配整批 Host。
func decodeHostImport(body io.Reader) ([]store.Host, error) {
	dec := json.NewDecoder(body)
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('[') {
		return nil, errors.New("请提交主机数组")
	}
	var hosts []store.Host
	for dec.More() {
		if len(hosts) == 1000 {
			return nil, errors.New("单次可导入 1–1000 台主机")
		}
		var host store.Host
		if err := dec.Decode(&host); err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, errors.New("请求体只能包含一个主机数组")
		}
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, errors.New("单次可导入 1–1000 台主机")
	}
	return hosts, nil
}

// 0 表示库中已有，正数表示当前批次内的记录编号。
func hostImportConflict(hosts, existing []store.Host) string {
	type endpoint struct {
		address string
		port    int
	}
	names := make(map[string]int)
	addresses := make(map[endpoint]int)
	for _, h := range existing {
		names[h.Name] = 0
		addresses[endpoint{h.Address, h.Port}] = 0
	}
	conflict := func(row, prev int, field string) string {
		if prev == 0 {
			return fmt.Sprintf("第 %d 条的%s已存在于主机清单", row, field)
		}
		return fmt.Sprintf("第 %d 条与第 %d 条的%s重复", row, prev, field)
	}
	for i, h := range hosts {
		addr := endpoint{h.Address, h.Port}
		if prev, ok := names[h.Name]; ok {
			return conflict(i+1, prev, "别名")
		}
		if prev, ok := addresses[addr]; ok {
			return conflict(i+1, prev, "地址和端口组合")
		}
		names[h.Name] = i + 1
		addresses[addr] = i + 1
	}
	return ""
}

func (s *Server) importHosts(c *gin.Context) {
	hosts, err := decodeHostImport(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			Fail(c, 413, "主机导入请求超过 12 MiB，请分批导入")
		} else {
			Fail(c, 400, "主机导入格式错误："+err.Error())
		}
		return
	}
	detail := map[string]any{"requested": len(hosts), "imported": int64(0)}
	c.Set("audit_detail", detail)
	for i := range hosts {
		if err := ansible.ValidateHost(&hosts[i]); err != nil {
			Fail(c, 400, fmt.Sprintf("第 %d 条：%s", i+1, err.Error()))
			return
		}
	}
	if conflict := hostImportConflict(hosts, nil); conflict != "" {
		Fail(c, 409, conflict)
		return
	}
	ctx := c.Request.Context()
	count, err := s.store.ImportHosts(ctx, hosts)
	var db *pgconn.PgError
	if err == nil {
		detail["imported"] = count
	} else if errors.As(err, &db) && db.Code == "23505" {
		// 由数据库唯一约束裁决并发冲突，仅在 COPY 回滚后补查清单以定位冲突记录。
		if existing, lookupErr := s.store.Hosts(ctx, nil); lookupErr == nil {
			if conflict := hostImportConflict(hosts, existing); conflict != "" {
				Fail(c, 409, conflict)
				return
			}
		}
	}
	automationResult(c, count, err)
}

func (s *Server) saveHost(c *gin.Context) {
	var req struct {
		store.Host
		PreviousKey string `json:"previousHostKey"`
	}
	v := &req.Host
	if !bindJSON(c, &req) {
		return
	}
	v.ID = c.Param("id")
	if err := ansible.ValidateHost(v); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	// 跳板配置在这里校验：环路、跳板机是否存在/启用、凭据是否有效。
	// 用主机自身 ID 判断环路，避免把自己设成自己的跳板。
	if err := s.validateJump(c.Request.Context(), v.ID, v.JumpHostID, v.JumpCredentialID); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	item, err := s.store.SaveHost(c.Request.Context(), *v, req.PreviousKey)
	automationResult(c, item, err)
}
func (s *Server) savePlaybook(c *gin.Context) {
	var v store.Playbook
	if !bindJSON(c, &v) {
		return
	}
	v.ID = c.Param("id")
	v.Name = strings.TrimSpace(v.Name)
	if err := ansible.ValidatePlaybook(v); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	item, err := s.store.SavePlaybook(c.Request.Context(), v)
	automationResult(c, item, err)
}

func (s *Server) syntaxCheck(c *gin.Context) {
	var v store.Playbook
	if !bindJSON(c, &v) {
		return
	}
	v.Name = "check"
	if err := ansible.ValidatePlaybook(v); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	if s.Automation.Runner.Binary == "" {
		Fail(c, 503, "未找到 ansible-playbook")
		return
	}
	if err := s.Automation.Runner.Syntax(c.Request.Context(), v); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	OK(c, true)
}

func (s *Server) jobs(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 1 || page > 1000000 {
		page = 1
	}
	v, err := s.store.Jobs(c.Request.Context(), c.Query("state"), strings.TrimSpace(c.Query("search")), page)
	automationResult(c, v, err)
}

type selection struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}
type runRequest struct {
	Playbook   selection      `json:"playbook"`
	Credential selection      `json:"credential"`
	Hosts      []selection    `json:"hosts"`
	Check      *bool          `json:"check"`
	Forks      int            `json:"forks"`
	Timeout    int            `json:"timeout"`
	Tags       string         `json:"tags"`
	Vars       map[string]any `json:"vars"`
}

func (s *Server) startJob(c *gin.Context) {
	if s.Automation.Runner.Binary == "" {
		Fail(c, 503, "未找到 ansible-playbook，请先配置执行器")
		return
	}
	var req runRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Check == nil {
		Fail(c, 400, "请显式指定执行模式 check，true 为预演，false 为正式执行")
		return
	}
	if len(req.Hosts) < 1 || len(req.Hosts) > 200 || req.Credential.ID == "" || req.Playbook.ID == "" {
		Fail(c, 400, "请选择剧本、凭据和 1–200 台目标主机")
		return
	}
	spec := store.JobSpec{Check: *req.Check, Forks: req.Forks, Timeout: req.Timeout, Tags: strings.TrimSpace(req.Tags), Vars: req.Vars, Count: len(req.Hosts)}
	if err := ansible.ValidateOptions(spec); err != nil {
		Fail(c, 400, err.Error())
		return
	}
	ctx := c.Request.Context()
	var err error
	spec.Playbook, err = s.store.Playbook(ctx, req.Playbook.ID)
	if err != nil {
		automationResult(c, nil, err)
		return
	}
	spec.Credential, err = s.store.Credential(ctx, req.Credential.ID)
	if err != nil {
		automationResult(c, nil, err)
		return
	}
	if spec.Playbook.Version != req.Playbook.Version || spec.Credential.Version != req.Credential.Version {
		Fail(c, 409, "剧本或凭据已更新，请刷新后重新确认")
		return
	}
	var ids []string
	versions := map[string]int{}
	for _, h := range req.Hosts {
		ids = append(ids, h.ID)
		versions[h.ID] = h.Version
	}
	spec.Hosts, err = s.store.Hosts(ctx, ids)
	if err != nil {
		automationResult(c, nil, err)
		return
	}
	if len(spec.Hosts) != len(ids) {
		Fail(c, 409, "目标主机重复或已删除")
		return
	}
	groups := map[string]bool{}
	for _, h := range spec.Hosts {
		if !h.Enabled || h.Version != versions[h.ID] {
			Fail(c, 409, "目标主机已变更或停用，请重新确认")
			return
		}
		if h.Username == "" && spec.Vars["ansible_user"] == nil {
			Fail(c, 400, "请先为主机 "+h.Name+" 设置 SSH 登录用户，或指定 ansible_user")
			return
		}
		groups[h.Group] = true
	}
	for _, h := range spec.Hosts {
		if groups[h.Name] {
			Fail(c, 400, "主机别名与分组名称冲突，请调整后执行")
			return
		}
	}
	result, err := s.Automation.Submit(ctx, spec, c.GetString("username"))
	automationResult(c, result, err)
}
