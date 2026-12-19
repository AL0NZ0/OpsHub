package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"opshub/internal/datasource"
	"opshub/internal/store"
)

func validateLogDSHeaders(extra map[string]any) error {
	if headers, ok := extra["headers"].(map[string]string); ok {
		for k, v := range headers {
			key := strings.NewReplacer("-", "", "_", "").Replace(k)
			if !esPublicHeader.MatchString(k) || esSensitiveHeader.MatchString(key) || strings.ContainsAny(v, "\r\n") {
				return fmt.Errorf("请求头格式无效或包含敏感字段，请通过认证方式保存凭据")
			}
			switch strings.ToLower(k) {
			case "content-length", "transfer-encoding", "host", "content-type", "accept-encoding", "connection", "x-http-method-override":
				return fmt.Errorf("不允许覆盖该请求头")
			}
		}
	}
	return nil
}

func validateLokiConfig(req *dsReq, cur *store.DataSource, u *url.URL, auth string, extra map[string]any) error {
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(req.URL, "?#") {
		return fmt.Errorf("Loki 地址不能包含凭据、查询参数或片段")
	}
	if auth != "none" {
		if auth != "basic" {
			req.Secret = strings.TrimSpace(req.Secret)
			if strings.ContainsAny(req.Secret, " \t\r\n") {
				return fmt.Errorf("请仅填写 Bearer Token 值，不带认证前缀或空格")
			}
		}
		if req.Secret == "" {
			if cur == nil || !cur.HasSecret || cur.AuthType != auth {
				return fmt.Errorf("请填写 Loki 认证凭据")
			}
			if cur.URL != u.String() {
				return fmt.Errorf("更换 Loki 地址时请重新输入认证凭据")
			}
		}
	}
	return validateLogDSHeaders(extra)
}

func (s *Server) lokiClient(c *gin.Context, ds *store.DataSource) (*datasource.LokiClient, bool) {
	if ds.Type != "loki" {
		Fail(c, 400, "仅 Loki 类型数据源支持日志查询")
		return nil, false
	}
	secret := s.dsSecret(ds)
	if ds.AuthType != "none" && secret == "" {
		Fail(c, 500, "数据源凭据不可用，请重新配置")
		return nil, false
	}
	cli, err := datasource.NewLokiClient(ds, secret)
	if err != nil {
		failDS(c, err)
		return nil, false
	}
	return cli, true
}

func (s *Server) lokiSearch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var query datasource.LokiSearchRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&query) != nil || dec.Decode(new(any)) != io.EOF {
		Fail(c, 400, "日志查询参数不合法，请检查时间、标签过滤条件和分页参数")
		return
	}
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	cli, ok := s.lokiClient(c, ds)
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

func (s *Server) lokiLabels(c *gin.Context) {
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	cli, ok := s.lokiClient(c, ds)
	if !ok {
		return
	}
	labels, err := cli.Labels(c.Request.Context())
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, labels)
}

func (s *Server) lokiLabelValues(c *gin.Context) {
	ds, err := s.store.GetDataSource(c.Request.Context(), c.Param("id"))
	if err != nil {
		failErr(c, err)
		return
	}
	cli, ok := s.lokiClient(c, ds)
	if !ok {
		return
	}
	values, err := cli.LabelValues(c.Request.Context(), c.Param("name"))
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		failDS(c, err)
		return
	}
	OK(c, values)
}
