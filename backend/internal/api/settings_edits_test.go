package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func TestIngestMetadataAndBodyLimit(t *testing.T) {
	s := &Server{cfg: &config.Config{WebhookToken: "fixture-only"}}
	r := gin.New()
	r.GET("/info", s.alertIngestInfo)
	r.POST("/webhook/:source", s.alertWebhook)
	for _, enabled := range []bool{true, false} {
		if !enabled {
			s.cfg.WebhookToken = ""
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/info", nil))
		var body struct {
			Data struct {
				TokenRequired bool
				TokenHeader   string
				Sources       []string
			}
		}
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != 200 || strings.Contains(w.Body.String(), "fixture-only") || body.Data.TokenRequired != enabled || body.Data.TokenHeader != "X-Webhook-Token" || len(body.Data.Sources) != 3 {
			t.Fatal("incorrect Webhook metadata")
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/webhook/generic", strings.NewReader(strings.Repeat(" ", 5<<20)+"x")))
	if w.Code != 413 {
		t.Fatalf("oversized payload status=%d", w.Code)
	}
}

func TestPrometheusCredentialScope(t *testing.T) {
	s := &Server{}
	cur := &store.DataSource{URL: "https://prom.example.test", Type: "prometheus", Username: "operator", AuthType: "basic", HasSecret: true}
	req := dsReq{Name: "Metrics", URL: cur.URL + "/api/v1/", AuthType: "basic", Username: cur.Username}
	if _, replace, err := s.parseDSReq(&req, cur); err != nil || replace {
		t.Fatalf("same endpoint edit: %v", err)
	}
	for _, change := range []func(*dsReq){
		func(d *dsReq) { d.Username = "other" },
		func(d *dsReq) { d.URL = "https://other.example.test" },
		func(d *dsReq) { d.URL = "https://u:fixture-only@prom.example.test"; d.AuthType = "none" },
		func(d *dsReq) { d.URL = cur.URL + "?key=fixture-only"; d.AuthType = "none" },
		func(d *dsReq) { d.Extra = map[string]any{"headers": map[string]any{"X-Api-Key": "fixture-only"}} },
	} {
		bad := req
		change(&bad)
		if _, _, err := s.parseDSReq(&bad, cur); err == nil || strings.Contains(err.Error(), "fixture-only") {
			t.Fatalf("invalid config accepted or echoed")
		}
	}
	for _, manage := range []bool{true, false} {
		ds := &store.DataSource{URL: "https://u:fixture-only@prom.example.test", Extra: map[string]any{"headers": map[string]any{"Authorization": "fixture-only"}}}
		filterDSResponse(ds, manage)
		raw, _ := json.Marshal(ds)
		if bytes.Contains(raw, []byte("fixture-only")) || (manage && ds.Extra["requiresReview"] != true) {
			t.Error("unsafe response to legacy configuration")
		}
	}
}

func TestPostgresSettingsEdits(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("requires disposable database")
	}
	db, err := store.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, box: box}
	r := gin.New()
	principal := &Principal{Perms: map[string]bool{"alerts:manage": true, "datasources:manage": true}}
	r.Use(func(c *gin.Context) { c.Set("principal", principal) })
	r.GET("/targets", s.listAlertTargets)
	r.POST("/targets", s.createAlertTarget)
	r.PUT("/targets/:id", s.updateAlertTarget)
	r.POST("/ds", s.createDataSource)
	r.GET("/ds", s.listDataSources)
	r.GET("/ds/:id", s.getDataSource)
	r.PATCH("/ds/:id", s.updateDataSource)
	type obj = map[string]any
	call := func(method, path string, body obj, want int, dst any) {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(b)))
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("fixture-only")) {
			t.Fatalf("%s %s unexpected response status=%d or credential returned", method, path, w.Code)
		}
		if dst != nil {
			var resp struct{ Data json.RawMessage }
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(resp.Data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var target targetView
	call("POST", "/targets", obj{"name": "ops", "url": "https://example.test/fixture-only?key=fixture-only", "secret": "fixture-only", "headers": obj{"X-Token": "fixture-only"}}, 200, &target)
	if !target.HasSecret || !target.HasHeaders || target.URL != "https://example.test/••••" {
		t.Fatal("target status lost")
	}
	call("GET", "/targets", nil, 200, nil)
	path := "/targets/" + target.ID
	before, err := db.GetAlertTarget(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", path, obj{"name": "edited", "updatedAt": target.UpdatedAt}, 200, nil)
	call("PUT", path, obj{"name": "stale", "updatedAt": target.UpdatedAt}, 409, nil)
	if _, err := db.UpdateAlertTarget(t.Context(), before); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale update at database")
	}
	call("PUT", path, obj{"name": "edited", "url": "https://other.example.test"}, 400, nil)
	saved, err := db.GetAlertTarget(t.Context(), target.ID)
	if err != nil || saved.URL != before.URL || saved.Secret != before.Secret || saved.Headers["X-Token"] != "fixture-only" {
		t.Fatal("edit lost target credentials")
	}
	call("PUT", path, obj{"name": "edited", "url": "https://other.example.test", "secret": "", "headers": obj{}}, 200, &target)
	if target.HasSecret || target.HasHeaders {
		t.Fatal("clear settings failed")
	}

	var ds store.DataSource
	input := obj{"name": "sample", "type": "prometheus", "authType": "bearer", "secret": "fixture-only", "url": "https://example.test", "extra": obj{"headers": obj{"X-Tenant": "demo"}}}
	call("POST", "/ds", input, 200, &ds)
	if !ds.HasSecret || ds.Extra["headers"] == nil {
		t.Fatal("missing manager settings")
	}
	delete(input, "secret")
	input["updatedAt"] = ds.UpdatedAt
	call("PATCH", "/ds/"+ds.ID, input, 200, nil)
	call("PATCH", "/ds/"+ds.ID, input, 409, nil)
	if _, err := db.UpdateDataSource(t.Context(), &ds, false); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale datasource update")
	}
	dsSaved, err := db.GetDataSource(t.Context(), ds.ID)
	if err != nil || s.dsSecret(dsSaved) != "fixture-only" {
		t.Fatal("unchanged credentials lost")
	}
	delete(input, "updatedAt")
	input["secret"] = "new-fixture-only"
	input["url"] = "https://other.example.test"
	call("PATCH", "/ds/"+ds.ID, input, 200, nil)
	dsSaved, err = db.GetDataSource(t.Context(), ds.ID)
	if err != nil || s.dsSecret(dsSaved) != "new-fixture-only" {
		t.Fatal("credential rotation failed")
	}
	principal.Perms = map[string]bool{"query:view": true, "alerts:view": true}
	var list []store.DataSource
	call("GET", "/ds", nil, 200, &list)
	var detail store.DataSource
	call("GET", "/ds/"+ds.ID, nil, 200, &detail)
	if len(list) != 1 || list[0].Extra["headers"] != nil || detail.Extra["headers"] != nil {
		t.Fatal("viewer received custom headers")
	}
	var targets []targetView
	call("GET", "/targets", nil, 200, &targets)
	if len(targets) != 1 || targets[0].URL != "••••" {
		t.Fatal("viewer received target address")
	}

	// 旧版本可把鉴权值放在请求头，确保只改备注不会静默丢失它。
	principal.Perms["datasources:manage"] = true
	dsSaved.Extra["headers"] = obj{"X-Api-Key": "fixture-only", "X-Tenant": "demo"}
	dsSaved.IsDefault = true
	legacy, err := db.UpdateDataSource(t.Context(), dsSaved, false)
	if err != nil {
		t.Fatal(err)
	}
	var warning store.DataSource
	call("GET", "/ds/"+ds.ID, nil, 200, &warning)
	if warning.Extra["requiresReview"] != true || warning.Extra["headers"] != nil {
		t.Fatal("legacy configuration not marked")
	}
	delete(input, "secret")
	input["updatedAt"] = legacy.UpdatedAt
	input["isDefault"] = true
	call("PATCH", "/ds/"+ds.ID, input, 409, nil)
	input["confirmReplaceHidden"] = true
	call("PATCH", "/ds/"+ds.ID, input, 200, &ds)
	if ds.Extra["requiresReview"] != nil {
		t.Fatal("legacy flags persisted after replacement")
	}
	if _, err = db.CreateDataSource(t.Context(), &store.DataSource{Name: "next", Type: "prometheus", URL: "https://next.example.test", AuthType: "none", IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	input["updatedAt"] = ds.UpdatedAt
	call("PATCH", "/ds/"+ds.ID, input, 409, nil)
	savedSources, err := db.ListDataSources(t.Context())
	if err != nil || len(savedSources) != 2 || savedSources[0].Name != "next" || !savedSources[0].IsDefault || savedSources[1].IsDefault {
		t.Fatal("stale edit changed current default source")
	}
}
