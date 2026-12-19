package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"opshub/internal/alerts"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func TestRoutingPermissions(t *testing.T) {
	router := gin.New()
	s := new(Server)
	s.registerAlertRouting(router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", &Principal{Perms: map[string]bool{"alerts:view": true}}) }))
	for _, path := range []string{"GET /alert-routing", "PUT /alert-routing", "POST /alert-routing/parse", "POST /alert-routing/export", "POST /alert-routing/preview", "POST /alert-routing/test"} {
		method, endpoint, _ := strings.Cut(path, " ")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1"+endpoint, nil))
		if w.Code != 403 {
			t.Fatalf("viewer allowed on %s", path)
		}
	}
}

func TestPostgresAlertPipeline(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("requires a disposable database")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: &config.Config{}, store: db, box: box, fwd: alerts.NewForwarder(db, box)}
	original, err := s.fwd.LoadPolicy(ctx)
	if err != nil || original.Version != 0 {
		t.Fatal("use only an empty test database")
	}
	user, err := db.CreateUser(ctx, "pipeline-user", "unused")
	if err != nil {
		t.Fatal(err)
	}
	principal := &Principal{UserID: user.ID, Perms: map[string]bool{"alerts:manage": true, "alerts:view": true, "query:view": true}}
	router := gin.New()
	g := router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) })
	s.registerAlertRouting(g)
	s.registerAlertRules(g)
	g.POST("/alerts/webhook/:source", s.alertWebhook)
	type obj = map[string]any
	call := func(method, path string, input any, code int, dst any) {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s code %d %s", method, path, w.Code, w.Body.String())
		}
		var result struct {
			Data json.RawMessage `json:"data"`
		}
		if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if dst != nil {
			if err = json.Unmarshal(result.Data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var cfg alerts.Routing
	call("POST", "/alert-routing/parse", obj{"yaml": fmt.Sprintf(`route:
  receiver: quiet
  group_wait: 0s
  group_interval: 1s
  routes:
  - receiver: platform
    matchers: ['severity="critical"']
receivers:
- name: quiet
- name: platform
  members: [engineer]
- name: engineer
  user_id: %s
`, user.ID)}, 200, &cfg)
	var preview alerts.Preview
	call("POST", "/alert-routing/preview", obj{"config": cfg, "labels": obj{"severity": "critical"}, "status": "firing"}, 200, &preview)
	if len(preview.Recipients) != 1 || preview.Recipients[0] != "engineer" {
		t.Fatal(preview)
	}
	call("POST", "/alert-routing/export", obj{"config": cfg}, 200, nil)
	policy := obj{"version": 0, "enabled": true, "config": cfg}
	call("PUT", "/alert-routing", policy, 200, nil)
	call("PUT", "/alert-routing", policy, 409, nil)
	call("POST", "/alert-routing/test", obj{"version": 0, "receiver": "platform"}, 409, nil)
	var pending struct {
		Count int `json:"count"`
	}
	call("GET", "/alert-inbox/unread", nil, 200, &pending)
	if pending.Count != 0 {
		t.Fatal("preview sent a real notification")
	}
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"web01"},"value":[123,"0"]}]}}`)
	}))
	defer prom.Close()
	ds, err := db.CreateDataSource(ctx, &store.DataSource{Type: "prometheus", Name: "pipeline", AuthType: "none", URL: prom.URL})
	if err != nil {
		t.Fatal(err)
	}
	var file store.AlertRuleFile
	call("POST", "/alert-rules", obj{"name": "service", "enabled": true, "datasourceId": ds.ID, "groups": []obj{{"name": "api", "rules": []obj{{"alert": "ServiceDown", "expr": "up == 0", "labels": obj{"severity": "critical"}}}}}}, 200, &file)
	done := make(chan struct{})
	go func() { defer close(done); s.fwd.Run(ctx) }()
	defer func() { cancel(); <-done }()
	tick := func() {
		if _, err = s.evaluateDueRules(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = s.forwardRuleEvents(ctx); err != nil {
			t.Fatal(err)
		}
	}
	waitNotice := func(want string) {
		t.Helper()
		for i := 0; i < 60; i++ {
			call("GET", "/alert-inbox/unread", nil, 200, &pending)
			if pending.Count == 0 {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			var data struct {
				Items []store.InboxItem `json:"items"`
			}
			call("GET", "/alert-inbox?unread=1", nil, 200, &data)
			if len(data.Items) != 1 || !strings.Contains(string(data.Items[0].Payload), want) {
				t.Fatalf("wrong inbox for %s: %v", want, data)
			}
			call("POST", "/alert-inbox/read", obj{"id": data.Items[0].ID}, 200, nil)
			return
		}
		t.Fatalf("did not receive %s", want)
	}
	tick()
	waitNotice("ServiceDown")
	call("DELETE", "/alert-rules/"+file.ID, nil, 200, nil)
	tick()
	waitNotice("resolved")
	call("POST", "/alerts/webhook/alertmanager", obj{"alerts": []obj{{"status": "firing", "labels": obj{"alertname": "Imported", "severity": "critical"}}}}, 200, nil)
	waitNotice("Imported")
	call("POST", "/alert-routing/test", obj{"version": 1, "receiver": "engineer"}, 200, nil)
	waitNotice("opshub-test")
}
