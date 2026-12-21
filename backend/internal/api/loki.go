package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"opshub/internal/datasource"
	"opshub/internal/store"
)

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
