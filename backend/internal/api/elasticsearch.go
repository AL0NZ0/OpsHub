package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"opshub/internal/datasource"
	"opshub/internal/store"
)

var esPublicHeader = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var esSensitiveHeader = regexp.MustCompile(`(?i)authorization|cookie|token|apikey|secret|password|credential`)

func validateESConfig(req *dsReq, cur *store.DataSource, u *url.URL, auth string, extra map[string]any) error {
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(req.URL, "?#") {
		return fmt.Errorf("Elasticsearch 地址不能包含凭据、查询参数或片段")
	}
	if auth != "none" {
		if auth != "basic" {
			req.Secret = strings.TrimSpace(req.Secret)
			if strings.ContainsAny(req.Secret, " \t\r\n") {
				return fmt.Errorf("请仅填写 Token 或已编码的 API Key 值，不带认证前缀")
			}
		}
		if req.Secret == "" {
			if cur == nil || !cur.HasSecret || cur.AuthType != auth {
				return fmt.Errorf("请填写 Elasticsearch 认证凭据")
			}
			if cur.URL != u.String() {
				return fmt.Errorf("更换 Elasticsearch 地址时请重新输入认证凭据")
			}
		}
	}
	opts, err := datasource.ParseESOptions(req.Extra)
	if err != nil {
		return err
	}
	extra["indexPattern"] = opts.IndexPattern
	extra["timeField"] = opts.TimeField
	extra["messageField"] = opts.MessageField
	return validateLogDSHeaders(extra)
}

func (s *Server) esClient(c *gin.Context, ds *store.DataSource) (*datasource.ESClient, bool) {
	if ds.Type != "elasticsearch" {
		Fail(c, 400, "仅 Elasticsearch 类型数据源支持日志查询")
		return nil, false
	}
	secret := s.dsSecret(ds)
	if ds.AuthType != "none" && secret == "" {
		Fail(c, 500, "数据源凭据不可用，请重新配置")
		return nil, false
	}
	cli, err := datasource.NewESClient(ds, secret)
	if err != nil {
		failDS(c, err)
		return nil, false
	}
	return cli, true
}

func (s *Server) esSearch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var query datasource.ESSearchRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&query) != nil || dec.Decode(new(any)) != io.EOF {
		Fail(c, 400, "日志查询参数不合法，请检查时间、过滤条件和分页参数")
		return
	}
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	cli, ok := s.esClient(c, ds)
	if !ok {
		return
	}
	result, err := cli.Search(c.Request.Context(), query)
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, result)
}
