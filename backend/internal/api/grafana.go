package api

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"opshub/internal/store"
)

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "/")
	if raw != "" && !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "http://" + raw
	}
	return raw
}

func (s *Server) grafanaToken(inst *store.GrafanaInstance) string {
	if len(inst.APITokenEnc) == 0 {
		return ""
	}
	plain, err := s.box.Decrypt(inst.APITokenEnc)
	if err != nil {
		return ""
	}
	return string(plain)
}

func grafanaHTTPClient(insecure bool) *http.Client {
	if !insecure {
		return &http.Client{Timeout: 20 * time.Second}
	}
	return &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // 用户显式开启跳过自签证书校验
	}
}

// grafanaRequest 向 Grafana 发请求，自动带 token；调用方负责关 resp.Body。
func (s *Server) grafanaRequest(inst *store.GrafanaInstance, method, path string, body []byte) (*http.Response, error) {
	full := strings.TrimRight(inst.BaseURL, "/") + path
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, full, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := s.grafanaToken(inst); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return grafanaHTTPClient(inst.InsecureTLS).Do(req)
}

func (s *Server) listGrafana(c *gin.Context) {
	list, err := s.store.ListGrafana(c.Request.Context())
	if err != nil {
		Fail(c, 500, "查询 Grafana 实例失败: "+err.Error())
		return
	}
	OK(c, list)
}

func (s *Server) getGrafana(c *gin.Context) {
	g, err := s.store.GetGrafana(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	OK(c, g)
}

type grafanaReq struct {
	Name        string `json:"name"`
	BaseURL     string `json:"baseUrl"`
	APIToken    string `json:"apiToken"`
	IsDefault   bool   `json:"isDefault"`
	InsecureTLS bool   `json:"insecureTls"`
	Note        string `json:"note"`
}

func (s *Server) createGrafana(c *gin.Context) {
	var req grafanaReq
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.BaseURL = normalizeBaseURL(req.BaseURL)
	if req.Name == "" || req.BaseURL == "" {
		Fail(c, 400, "名称和地址必填")
		return
	}
	u, err := url.Parse(req.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		Fail(c, 400, "Grafana 地址不合法")
		return
	}
	var enc []byte
	if req.APIToken != "" {
		enc, err = s.box.Encrypt([]byte(req.APIToken))
		if err != nil {
			Fail(c, 500, "加密 token 失败")
			return
		}
	}
	g, err := s.store.CreateGrafana(c.Request.Context(), &store.GrafanaInstance{
		Name: req.Name, BaseURL: req.BaseURL, APITokenEnc: enc, IsDefault: req.IsDefault, InsecureTLS: req.InsecureTLS, Note: req.Note,
	})
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "Grafana 名称已存在")
			return
		}
		Fail(c, 500, "保存 Grafana 实例失败: "+err.Error())
		return
	}
	OK(c, g)
}

func (s *Server) updateGrafana(c *gin.Context) {
	cur, err := s.store.GetGrafana(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	var req grafanaReq
	if !bindJSON(c, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.BaseURL = normalizeBaseURL(req.BaseURL)
	if req.Name == "" || req.BaseURL == "" {
		Fail(c, 400, "名称和地址必填")
		return
	}
	cur.Name, cur.BaseURL, cur.IsDefault, cur.InsecureTLS, cur.Note = req.Name, req.BaseURL, req.IsDefault, req.InsecureTLS, req.Note
	replaceToken := req.APIToken != ""
	if replaceToken {
		enc, err := s.box.Encrypt([]byte(req.APIToken))
		if err != nil {
			Fail(c, 500, "加密 token 失败")
			return
		}
		cur.APITokenEnc = enc
	}
	updated, err := s.store.UpdateGrafana(c.Request.Context(), cur, replaceToken)
	if err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			Fail(c, 409, "Grafana 名称已存在")
			return
		}
		failErr(c, err)
		return
	}
	OK(c, updated)
}

func (s *Server) deleteGrafana(c *gin.Context) {
	if err := s.store.DeleteGrafana(c.Request.Context(), c.Param("id")); err != nil {
		failErr(c, err)
		return
	}
	OK(c, gin.H{"ok": true})
}

func (s *Server) testGrafana(c *gin.Context) {
	inst, err := s.store.GetGrafana(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	resp, err := s.grafanaRequest(inst, http.MethodGet, "/api/health", nil)
	if err != nil {
		Fail(c, 502, "连接 Grafana 失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != 200 {
		Fail(c, 502, fmt.Sprintf("Grafana 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	OK(c, gin.H{"ok": true, "health": out})
}

func (s *Server) grafanaDashboards(c *gin.Context) {
	inst, err := s.store.GetGrafana(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	resp, err := s.grafanaRequest(inst, http.MethodGet, "/api/search?type=dash-db&limit=500", nil)
	if err != nil {
		Fail(c, 502, "请求 Grafana 失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		Fail(c, 502, fmt.Sprintf("Grafana 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	var raw []struct {
		UID         string   `json:"uid"`
		Title       string   `json:"title"`
		URL         string   `json:"url"`
		FolderTitle string   `json:"folderTitle"`
		FolderUID   string   `json:"folderUid"`
		Tags        []string `json:"tags"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		Fail(c, 502, "解析 Grafana 响应失败")
		return
	}
	prefix := builtProxyPrefix(inst.ID)
	out := make([]map[string]any, 0, len(raw))
	for _, d := range raw {
		u := d.URL
		if u == "" && d.UID != "" {
			u = "/d/" + d.UID
		}
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		out = append(out, map[string]any{
			"uid": d.UID, "title": d.Title, "url": u, "folderTitle": d.FolderTitle, "tags": d.Tags,
			// 不带 kiosk：Grafana 9 的 kiosk 会把模版变量筛选栏（K8S/节点/命名空间/Pod 等）一起隐藏；
			// 改为由代理往 HTML 注入 CSS 隐藏 Grafana 壳层（左侧图标栏 + 顶部导航/时间条），保留变量栏与面板。
			"embedUrl": prefix + u + sep + "orgId=1",
		})
	}
	OK(c, gin.H{"items": out, "count": len(out)})
}

func builtProxyPrefix(id string) string {
	return "/api/v1/grafana/" + id + "/proxy"
}

// grafanaProxy 同源反向代理 Grafana：隐藏 token、去 X-Frame-Options 以便 iframe 嵌入。
// grafanaEmbedCSS 注入到代理返回的 Grafana HTML：隐藏 Grafana 自带导航壳层，保留看板内容与模版变量筛选栏。
// 仅在 OpsHub 代理链路生效，不改动上游 Grafana 本身。
const grafanaEmbedCSS = `<style id="opshub-grafana-embed">` +
	`nav[data-testid="sidemenu"]{display:none!important}` +
	`.grafana-app>div:has(>nav[data-testid="sidemenu"]){display:none!important}` +
	`header[data-testid="data-testid Dashboard navigation"]{display:none!important}` +
	`.submenu-controls{padding-top:8px!important;padding-bottom:4px!important}` +
	`</style>`

func (s *Server) grafanaProxy(c *gin.Context) {
	inst, err := s.store.GetGrafana(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	target, err := url.Parse(inst.BaseURL)
	if err != nil {
		Fail(c, 500, "Grafana 地址配置有误")
		return
	}
	tok := s.grafanaToken(inst)
	prefix := builtProxyPrefix(inst.ID)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = grafanaHTTPClient(inst.InsecureTLS).Transport
	if proxy.Transport == nil {
		proxy.Transport = http.DefaultTransport
	}
	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
		req.Header.Del("Cookie")
		req.Header.Del("Authorization")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		// 代理以浏览器会话访问 Grafana，不需要浏览器端伪造来源
		req.Header.Del("Origin")
		req.Header.Del("Referer")
		// 让上游返回未压缩内容，方便改写 HTML；Go Transport 会在需要时自行协商 gzip 并解压
		req.Header.Set("Accept-Encoding", "identity")
	}
	// Grafana 默认按根路径部署（HTML 内 <base href="/">，bootData.appSubUrl=""）。
	// 这里挂在 /api/v1/grafana/<id>/proxy 子路径下，需要把 base 与 appSubUrl 改写到代理前缀，
	// 否则静态资源与 /api 请求会落到平台自身的根路径上。
	reBase := regexp.MustCompile(`(?i)<base\s+href="[^"]*"\s*/?>`)
	reSubURL := regexp.MustCompile(`"appSubUrl"\s*:\s*"[^"]*"`)
	proxy.ModifyResponse = func(resp *http.Response) error {
		resp.Header.Del("X-Frame-Options")
		resp.Header.Del("Content-Security-Policy")
		resp.Header.Del("Set-Cookie")
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if !strings.HasPrefix(ct, "text/html") {
			return nil
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		html := string(body)
		base := prefix + "/"
		if reBase.MatchString(html) {
			html = reBase.ReplaceAllString(html, `<base href="`+base+`"/>`)
		} else if idx := strings.Index(strings.ToLower(html), "<head>"); idx >= 0 {
			html = html[:idx+6] + `<base href="` + base + `"/>` + html[idx+6:]
		}
		html = reSubURL.ReplaceAllString(html, `"appSubUrl":"`+prefix+`"`)
		// 注入嵌入样式：隐藏 Grafana 左侧图标栏与顶部导航条（含它自带的时间选择器），
		// 让看板顶部的模版变量下拉（如 K8S/节点/命名空间/微服务/Pod/datasource）保留可用，平台顶栏已提供时间范围与刷新。
		if !strings.Contains(html, `id="opshub-grafana-embed"`) {
			if idx := strings.LastIndex(strings.ToLower(html), "</head>"); idx >= 0 {
				html = html[:idx] + grafanaEmbedCSS + html[idx:]
			} else {
				html = grafanaEmbedCSS + html
			}
		}
		nb := []byte(html)
		resp.Body = io.NopCloser(bytes.NewReader(nb))
		resp.ContentLength = int64(len(nb))
		resp.Header.Set("Content-Length", strconv.Itoa(len(nb)))
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Transfer-Encoding")
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(gin.H{"code": 502, "message": "Grafana 代理失败: " + err.Error()})
	}

	stripped := strings.TrimPrefix(c.Request.URL.Path, prefix)
	if stripped == "" {
		stripped = "/"
	}
	r2 := c.Request.Clone(c.Request.Context())
	u2 := *c.Request.URL
	u2.Path = stripped
	u2.RawPath = ""
	r2.URL = &u2
	proxy.ServeHTTP(c.Writer, r2)
}
