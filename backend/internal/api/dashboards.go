package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"opshub/internal/store"
)

// 自研可视化大盘：保存 Grafana 兼容的 dashboard JSON 本体，导入时校验基本结构并提取元数据（uid/title/tags）。
// 真正的渲染与查询由前端完成（走统一数据源接口），后端只负责存储与导入/导出。

type dashboardImportReq struct {
	Dashboard    json.RawMessage `json:"dashboard"`
	Folder       string          `json:"folder"`
	DatasourceID string          `json:"datasourceId"`
	Source       string          `json:"source"`
	Overwrite    bool            `json:"overwrite"`
}

func (s *Server) listDashboards(c *gin.Context) {
	list, err := s.store.ListDashboards(c.Request.Context())
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, list)
}

func (s *Server) getDashboard(c *gin.Context) {
	d, err := s.store.GetDashboard(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, d)
}

// sanitizeUID 只保留 Grafana uid 允许的字符（字母/数字/_/-），最长 40。
func sanitizeUID(uid string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(uid) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
			if b.Len() >= 40 {
				break
			}
		}
	}
	return b.String()
}

func genDashboardUID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "d-imported"
	}
	return "d" + hex.EncodeToString(b)
}

// normalizeDashboardJSON 校验并压缩看板 JSON；兼容 {dashboard:{...}, meta, __inputs} 包装格式。
func normalizeDashboardJSON(raw json.RawMessage) (json.RawMessage, string, string, []string, string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, "", "", nil, "", fmt.Errorf("缺少 dashboard 内容（需要 Grafana 看板 JSON）")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, "", "", nil, "", fmt.Errorf("看板 JSON 解析失败: %v", err)
	}
	// Grafana 导出文件：{meta:{...}, dashboard:{...}, __inputs:[...]}，且外层没有 panels
	if inner, ok := probe["dashboard"]; ok && len(inner) > 0 {
		if _, hasPanels := probe["panels"]; !hasPanels {
			raw = bytes.TrimSpace(inner)
			if err := json.Unmarshal(raw, &probe); err != nil {
				return nil, "", "", nil, "", fmt.Errorf("看板 JSON 解析失败: %v", err)
			}
		}
	}
	if len(probe) == 0 {
		return nil, "", "", nil, "", fmt.Errorf("看板 JSON 不能是空对象")
	}
	if _, hasPanels := probe["panels"]; !hasPanels {
		if _, hasTitle := probe["title"]; !hasTitle {
			return nil, "", "", nil, "", fmt.Errorf("不是有效的 Grafana 看板 JSON（缺少 panels 字段）")
		}
	}
	var meta struct {
		UID         string   `json:"uid"`
		Title       string   `json:"title"`
		Tags        []string `json:"tags"`
		Description string   `json:"description"`
	}
	_ = json.Unmarshal(raw, &meta)
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, "", "", nil, "", fmt.Errorf("看板 JSON 解析失败: %v", err)
	}
	return compact.Bytes(), meta.UID, meta.Title, meta.Tags, meta.Description, nil
}

// importDashboard：POST /dashboards/import
// body { dashboard: 看板 JSON（本体或 Grafana 导出包装文件）, folder?, datasourceId?, source?, overwrite? }
func (s *Server) importDashboard(c *gin.Context) {
	var req dashboardImportReq
	if !bindJSON(c, &req) {
		return
	}
	data, rawUID, rawTitle, tags, desc, err := normalizeDashboardJSON(req.Dashboard)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	uid := sanitizeUID(rawUID)
	if uid == "" {
		uid = genDashboardUID()
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		title = "未命名看板"
	}
	if tags == nil {
		tags = []string{}
	}
	src := strings.TrimSpace(req.Source)
	if src == "" {
		src = "import"
	}
	d := &store.Dashboard{
		UID:         uid,
		Title:       title,
		Folder:      strings.TrimSpace(req.Folder),
		Tags:        tags,
		Description: strings.TrimSpace(desc),
		Source:      src,
		Data:        data,
	}
	if dsID := strings.TrimSpace(req.DatasourceID); dsID != "" {
		if _, err := s.store.GetDataSource(c.Request.Context(), dsID); err != nil {
			Fail(c, 400, "指定的数据源不存在")
			return
		}
		d.DatasourceID = &dsID
	}
	ctx := c.Request.Context()
	existing, err := s.store.GetDashboardByUID(ctx, uid)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		failErr(c, err)
		return
	}
	if existing != nil {
		if !req.Overwrite {
			Fail(c, 409, fmt.Sprintf("已存在相同 uid（%s）的看板「%s」，确认覆盖后再导入", uid, existing.Title))
			return
		}
		d.ID = existing.ID
		if d.Description == "" {
			d.Description = existing.Description
		}
		out, err := s.store.UpdateDashboard(ctx, d)
		if err != nil {
			failErr(c, err)
			return
		}
		OK(c, out)
		return
	}
	out, err := s.store.CreateDashboard(ctx, d)
	if err != nil {
		if errors.Is(err, store.ErrDashboardExists) {
			Fail(c, 409, "已存在相同 uid 的看板，确认覆盖后再导入")
			return
		}
		failErr(c, err)
		return
	}
	OK(c, out)
}

type dashboardUpdateReq struct {
	Title        *string         `json:"title"`
	Folder       *string         `json:"folder"`
	Tags         *[]string       `json:"tags"`
	Description  *string         `json:"description"`
	DatasourceID *string         `json:"datasourceId"`
	Data         json.RawMessage `json:"data"`
}

// updateDashboard：PUT/PATCH /dashboards/:id，字段缺省保持不变；data 传入则整体替换并同步 title/tags。
func (s *Server) updateDashboard(c *gin.Context) {
	ctx := c.Request.Context()
	cur, err := s.store.GetDashboard(ctx, c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	var req dashboardUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" {
			Fail(c, 400, "看板标题不能为空")
			return
		}
		cur.Title = t
	}
	if req.Folder != nil {
		cur.Folder = strings.TrimSpace(*req.Folder)
	}
	if req.Tags != nil {
		cur.Tags = *req.Tags
		if cur.Tags == nil {
			cur.Tags = []string{}
		}
	}
	if req.Description != nil {
		cur.Description = *req.Description
	}
	if req.DatasourceID != nil {
		id := strings.TrimSpace(*req.DatasourceID)
		if id == "" {
			cur.DatasourceID = nil
		} else {
			if _, err := s.store.GetDataSource(ctx, id); err != nil {
				Fail(c, 400, "指定的数据源不存在")
				return
			}
			cur.DatasourceID = &id
		}
	}
	if len(bytes.TrimSpace(req.Data)) > 0 && string(bytes.TrimSpace(req.Data)) != "null" {
		data, rawUID, rawTitle, tags, desc, err := normalizeDashboardJSON(req.Data)
		if err != nil {
			Fail(c, 400, err.Error())
			return
		}
		cur.Data = data
		if req.Title == nil && strings.TrimSpace(rawTitle) != "" {
			cur.Title = strings.TrimSpace(rawTitle)
		}
		if req.Tags == nil {
			if tags == nil {
				tags = []string{}
			}
			cur.Tags = tags
		}
		if req.Description == nil && strings.TrimSpace(desc) != "" {
			cur.Description = strings.TrimSpace(desc)
		}
		if cur.UID == "" && sanitizeUID(rawUID) != "" {
			cur.UID = sanitizeUID(rawUID)
		}
	}
	out, err := s.store.UpdateDashboard(ctx, cur)
	if err != nil {
		if errors.Is(err, store.ErrDashboardExists) {
			Fail(c, 409, "已存在相同 uid 的看板")
			return
		}
		failErr(c, err)
		return
	}
	OK(c, out)
}

func (s *Server) deleteDashboard(c *gin.Context) {
	if err := s.store.DeleteDashboard(c.Request.Context(), c.Param("id")); err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"deleted": true})
}

// exportDashboard：GET /dashboards/:id/export，原样下载看板 JSON（可直接再导入 Grafana / OpsHub）。
func (s *Server) exportDashboard(c *gin.Context) {
	d, err := s.store.GetDashboard(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	name := sanitizeUID(d.UID)
	if name == "" {
		name = "dashboard"
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.json"`, name))
	c.Data(http.StatusOK, "application/json; charset=utf-8", d.Data)
}
