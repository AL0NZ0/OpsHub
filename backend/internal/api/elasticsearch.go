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
