package api

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/datasource"
	"opshub/internal/store"
)

var supportedDSTypes = map[string]bool{
	"prometheus":    true,
	"elasticsearch": true,
	"loki":          true,
}

func (s *Server) dsSecret(ds *store.DataSource) string {
	if len(ds.SecretEnc) == 0 {
		return ""
	}
	plain, err := s.box.Decrypt(ds.SecretEnc)
	if err != nil {
		return ""
	}
	return string(plain)
}

type dsReq struct {
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	URL         string         `json:"url"`
	AuthType    string         `json:"authType"`
	Username    string         `json:"username"`
	Secret      string         `json:"secret"`
	InsecureTLS bool           `json:"insecureTls"`
	IsDefault   bool           `json:"isDefault"`
	Note        string         `json:"note"`
	Extra       map[string]any `json:"extra"`
}

func toFloatAny(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// sanitizeDSExtra 只保留约定字段：timeoutSeconds（1-300 秒）与 headers（自定义请求头，例如 X-Scope-OrgID）。
func sanitizeDSExtra(in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range in {
		switch k {
		case "timeoutSeconds":
			if f, ok := toFloatAny(v); ok {
				if f < 1 || f > 300 {
					return nil, fmt.Errorf("超时时间需在 1-300 秒之间")
				}
				out[k] = int(f)
			}
		case "headers":
			m := map[string]string{}
			switch h := v.(type) {
			case map[string]any:
				for hk, hv := range h {
					if ks := strings.TrimSpace(hk); ks != "" {
						m[ks] = strings.TrimSpace(fmt.Sprint(hv))
					}
				}
			case map[string]string:
				for hk, hv := range h {
					if ks := strings.TrimSpace(hk); ks != "" {
						m[ks] = strings.TrimSpace(hv)
					}
				}
			}
			if len(m) > 0 {
				out[k] = m
			}
		}
	}
	return out, nil
}

// parseDSReq 校验并归一化请求；cur 非空表示编辑。返回是否替换 secret。
func (s *Server) parseDSReq(req *dsReq, cur *store.DataSource) (*store.DataSource, bool, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, false, fmt.Errorf("请输入数据源名称")
	}
	typ := strings.TrimSpace(strings.ToLower(req.Type))
	if cur != nil {
		// 类型创建后不可修改，避免已有查询/配置失配
		typ = cur.Type
	} else if typ == "" {
		typ = "prometheus"
	}
	if !supportedDSTypes[typ] {
		return nil, false, fmt.Errorf("暂不支持的数据源类型: %s", typ)
	}
	trimmedURL := strings.TrimSpace(req.URL)
	if trimmedURL == "" {
		return nil, false, fmt.Errorf("请输入数据源地址")
	}
	if i := strings.Index(trimmedURL, "://"); i >= 0 {
		sc := strings.ToLower(trimmedURL[:i])
		if sc != "http" && sc != "https" {
			return nil, false, fmt.Errorf("数据源地址不合法，需为 http(s)://host:port 形式")
		}
	}
	rawURL := normalizeBaseURL(trimmedURL)
	// 容错：用户常把 Prometheus HTTP API 路径 /api/v1 一起粘进来，自动去掉
	if typ == "prometheus" && strings.HasSuffix(strings.ToLower(rawURL), "/api/v1") {
		rawURL = strings.TrimRight(rawURL[:len(rawURL)-len("/api/v1")], "/")
	}
	// 容错：粘贴完整的 Loki HTTP API 地址时回退到根地址
	if typ == "loki" && strings.HasSuffix(strings.ToLower(rawURL), "/loki/api/v1") {
		rawURL = strings.TrimRight(rawURL[:len(rawURL)-len("/loki/api/v1")], "/")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false, fmt.Errorf("数据源地址不合法，需为 http(s)://host:port 形式")
	}
	authType := strings.TrimSpace(strings.ToLower(req.AuthType))
	if authType == "" {
		authType = "none"
	}
	switch authType {
	case "none", "basic", "bearer":
	case "apikey":
		if typ != "elasticsearch" {
			return nil, false, fmt.Errorf("该数据源不支持 API Key 认证")
		}
	default:
		return nil, false, fmt.Errorf("不支持的认证方式: %s", authType)
	}
	username := strings.TrimSpace(req.Username)
	if authType == "basic" && username == "" {
		return nil, false, fmt.Errorf("基本认证需要填写用户名")
	}
	if cur == nil && authType == "bearer" && req.Secret == "" {
		return nil, false, fmt.Errorf("Bearer Token 认证需要填写 Token")
	}
	if cur != nil && cur.AuthType != authType && authType != "none" && req.Secret == "" {
		return nil, false, fmt.Errorf("切换认证方式时请填写新的密码或 Token")
	}
	extra, err := sanitizeDSExtra(req.Extra)
	if err != nil {
		return nil, false, err
	}
	if typ == "elasticsearch" {
		if err := validateESConfig(req, cur, u, authType, extra); err != nil {
			return nil, false, err
		}
		if authType != "basic" {
			username = ""
		}
	}
	if typ == "loki" {
		if err := validateLokiConfig(req, cur, u, authType, extra); err != nil {
			return nil, false, err
		}
		if authType != "basic" {
			username = ""
		}
	}
	ds := &store.DataSource{
		Name:        name,
		Type:        typ,
		URL:         rawURL,
		AuthType:    authType,
		Username:    username,
		InsecureTLS: req.InsecureTLS,
		IsDefault:   req.IsDefault,
		Note:        strings.TrimSpace(req.Note),
		Extra:       extra,
	}
	replaceSecret := false
	if authType == "none" {
		// 关闭认证时清空已存凭据
		replaceSecret = cur != nil && cur.HasSecret
		ds.SecretEnc = nil
	} else if req.Secret != "" {
		enc, err := s.box.Encrypt([]byte(req.Secret))
		if err != nil {
			return nil, false, fmt.Errorf("加密凭据失败")
		}
		ds.SecretEnc = enc
		replaceSecret = true
	}
	return ds, replaceSecret, nil
}

func (s *Server) listDataSources(c *gin.Context) {
	list, err := s.store.ListDataSources(c.Request.Context())
	if err != nil {
		Fail(c, 500, "查询数据源失败: "+err.Error())
		return
	}
	if !principalOf(c).CanAny("datasources:view", "query:view") {
		metrics := list[:0]
		for _, ds := range list {
			if ds.Type == "prometheus" {
				metrics = append(metrics, ds)
			}
		}
		list = metrics
	}
	OK(c, list)
}

func (s *Server) getDataSource(c *gin.Context) {
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	if (ds.Type == "elasticsearch" || ds.Type == "loki") && !principalOf(c).CanAny("datasources:view", "query:view") {
		s.deny(c, "datasources:view", "query:view")
		return
	}
	OK(c, ds)
}

func (s *Server) createDataSource(c *gin.Context) {
	var req dsReq
	if !bindJSON(c, &req) {
		return
	}
	ds, _, err := s.parseDSReq(&req, nil)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	created, err := s.store.CreateDataSource(c.Request.Context(), ds)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "数据源名称已存在")
			return
		}
		Fail(c, 500, "保存数据源失败: "+err.Error())
		return
	}
	OK(c, created)
}

func (s *Server) updateDataSource(c *gin.Context) {
	cur, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	var req dsReq
	if !bindJSON(c, &req) {
		return
	}
	ds, replaceSecret, err := s.parseDSReq(&req, cur)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	ds.ID = cur.ID
	updated, err := s.store.UpdateDataSource(c.Request.Context(), ds, replaceSecret)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "数据源名称已存在")
			return
		}
		failErr(c, err)
		return
	}
	OK(c, updated)
}

func (s *Server) deleteDataSource(c *gin.Context) {
	if err := s.store.DeleteDataSource(c.Request.Context(), c.Param("id")); err != nil {
		var fk *pgconn.PgError
		if errors.As(err, &fk) && fk.Code == "23503" {
			Fail(c, 409, "数据源仍被告警规则引用，请先更换规则的数据源或删除规则")
			return
		}
		failErr(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

func (s *Server) testDataSource(c *gin.Context) {
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	switch ds.Type {
	case "elasticsearch":
		cli, ok := s.esClient(c, ds)
		if !ok {
			return
		}
		res, err := cli.Test(c.Request.Context())
		if err != nil {
			failDS(c, err)
			return
		}
		OK(c, res)
	case "loki":
		cli, ok := s.lokiClient(c, ds)
		if !ok {
			return
		}
		res, err := cli.Test(c.Request.Context())
		if err != nil {
			failDS(c, err)
			return
		}
		OK(c, res)
	case "prometheus":
		cli := datasource.NewPromClient(ds, s.dsSecret(ds))
		res, err := cli.Test(c.Request.Context())
		if err != nil {
			failDS(c, err)
			return
		}
		res["type"] = ds.Type
		res["url"] = ds.URL
		OK(c, res)
	default:
		Fail(c, 400, "暂不支持测试该类型数据源")
	}
}

func failDS(c *gin.Context, err error) {
	// 数据源侧失败在服务端留痕，便于排查（响应体只给前端可读文案）
	log.Printf("[datasource] %s %s ds=%s 失败: %v", c.Request.Method, c.FullPath(), c.Param("id"), err)
	var qe *datasource.QueryError
	if errors.As(err, &qe) {
		Fail(c, 400, qe.Message)
		return
	}
	var ue *datasource.UpstreamError
	if errors.As(err, &ue) {
		Fail(c, 502, ue.Message)
		return
	}
	failErr(c, err)
}

// promClientFor 取出数据源并构造 Prometheus 客户端（仅 prometheus 类型可用）。
func (s *Server) promClientFor(c *gin.Context) (*datasource.PromClient, bool) {
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return nil, false
	}
	if ds.Type != "prometheus" {
		Fail(c, 400, "仅 Prometheus 类型数据源支持 PromQL 查询")
		return nil, false
	}
	return datasource.NewPromClient(ds, s.dsSecret(ds)), true
}

type promInstantReq struct {
	Expr string   `json:"expr"`
	Time *float64 `json:"time"`
}

func (s *Server) promInstantQuery(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	var req promInstantReq
	if !bindJSON(c, &req) {
		return
	}
	ts := time.Now()
	if req.Time != nil && *req.Time > 0 {
		ts = time.Unix(0, int64(*req.Time*1e9))
	}
	res, err := cli.InstantQuery(c.Request.Context(), req.Expr, ts)
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}

type promRangeReq struct {
	Expr  string  `json:"expr"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Step  float64 `json:"step"`
}

func (s *Server) promRangeQuery(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	var req promRangeReq
	if !bindJSON(c, &req) {
		return
	}
	res, err := cli.RangeQuery(c.Request.Context(), req.Expr, req.Start, req.End, req.Step)
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}

func (s *Server) promLabels(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	res, err := cli.Labels(c.Request.Context())
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}

func (s *Server) promLabelValues(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	matches := append(c.QueryArray("match[]"), c.QueryArray("match")...)
	res, err := cli.LabelValues(c.Request.Context(), c.Param("name"), matches)
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}

func (s *Server) promMetrics(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	res, err := cli.Metrics(c.Request.Context())
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}

func (s *Server) promMetadata(c *gin.Context) {
	cli, ok := s.promClientFor(c)
	if !ok {
		return
	}
	res, err := cli.Metadata(c.Request.Context())
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, res)
}
