package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"opshub/internal/alerts"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func ruleTestRouter(s *Server, permissions ...string) *gin.Engine {
	router := gin.New()
	principal := &Principal{Perms: map[string]bool{}}
	for _, key := range permissions {
		principal.Perms[key] = true
	}
	s.registerAlertRules(router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) }))
	return router
}

func TestAlertRulePermissions(t *testing.T) {
	const base = "/api/v1/alert-rules"
	check := func(r *gin.Engine, method, path, body string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, base+path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
	}
	for _, p := range [][]string{{"alerts:view"}, {"alerts:manage"}, {"query:view"}} {
		r := ruleTestRouter(new(Server), p...)
		check(r, "POST", "", "{}", 403)
		check(r, "POST", "/preview", "{}", 403)
		check(r, "PUT", "/123", "{}", 403)
		check(r, "DELETE", "/123", "", 403)
	}
	r := ruleTestRouter(new(Server), "alerts:view")
	check(r, "POST", "/convert", `{"yaml":"groups: [{name: prod, rules: [{alert: Down, expr: up}]}]"}`, 200)
	check(r, "POST", "/convert", `{"groups":[{"name":"prod","rules":[{"alert":"Down","fr":"5m","expr":"up"}]}]}`, 400)
	check(r, "POST", "/convert", `{"yaml":"groups: []","groups":[]}`, 400)
	check(r, "POST", "/convert", `{"yaml":"groups: []"} {}`, 400)
	check(r, "POST", "/convert", strings.Repeat(" ", 1<<20)+"{}", 413)
}

// TestPostgresAlertRules uses only a disposable database and a local Prometheus stub.
// Exercise the HTTP contract, state restoration, stale-result rejection and atomic delivery.
func TestPostgresAlertRules(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var mode, queries atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/api/v1/query" || r.URL.Query().Get("query") != "up == 0" {
			http.Error(w, "invalid test request", 400)
			return
		}
		queries.Add(1)
		switch mode.Load() {
		case 1:
			http.Error(w, "sensitive upstream response", 503)
		case 2:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case 3:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"example"},"value":[124,"0.0"]}]}}`)
		default:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"example"},"value":[123,"0"]}]}}`)
		}
	}))
	defer prom.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := box.Encrypt([]byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("RuleTest%d", time.Now().UnixNano())
	ds, err := db.CreateDataSource(ctx, &store.DataSource{Name: name, Type: "prometheus", URL: prom.URL, AuthType: "bearer", SecretEnc: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_rule_files WHERE datasource_id=$1", ds.ID)
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_sources WHERE title=$1", name)
		_ = db.DeleteDataSource(ctx, ds.ID)
	}()
	server := &Server{store: db, box: box, fwd: alerts.NewForwarder(db, box)}
	router := ruleTestRouter(server, "alerts:view", "alerts:manage", "query:view")
	type obj = map[string]any
	call := func(method, path string, input any, code int, dst any) {
		t.Helper()
		body, _ := json.Marshal(input)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/alert-rules"+path, bytes.NewReader(body)))
		if w.Code != code || strings.Contains(w.Body.String(), "sensitive upstream response") {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		if dst != nil {
			var body struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(body.Data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	group := store.AlertRuleGroup{Name: "fixture", Rules: []store.AlertRule{{
		Alert: name, Expr: "up == 0", Annotations: map[string]string{"summary": "{{ $labels.instance }} unavailable"},
	}}}
	draft := obj{"datasourceId": ds.ID, "groups": []store.AlertRuleGroup{group}}
	var preview struct {
		Results []rulePreview `json:"results"`
	}
	call("POST", "/preview", draft, 200, &preview)
	if len(preview.Results) != 1 || preview.Results[0].Total != 1 || preview.Results[0].Samples[0].Annotations["summary"] != "example unavailable" {
		t.Fatalf("bad preview: %+v", preview)
	}
	var files []store.AlertRuleFile
	call("GET", "", nil, 200, &files)
	if len(files) != 0 {
		t.Fatal("preview persisted rules or test database not empty")
	}
	draft["name"], draft["enabled"] = name, true
	var saved store.AlertRuleFile
	call("POST", "", draft, 200, &saved)
	call("POST", "", draft, 409, nil)
	if saved.DatasourceName != name || len(saved.States) != 1 || saved.States[0].LastEvaluatedAt != nil {
		t.Fatalf("invalid saved rule: %+v", saved)
	}
	if err := db.DeleteDataSource(ctx, ds.ID); err == nil {
		t.Fatal("rule datasource deleted")
	}

	changes := func(want string) {
		t.Helper()
		items, err := db.RuleEvents(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(items) != 0 {
				t.Fatalf("unexpected pending notifications %#v", items)
			}
			return
		}
		if len(items) != 1 || items[0].Alert.Status != want {
			t.Fatalf("wanted %s, got %#v", want, items)
		}
		if _, err := server.forwardRuleEvents(ctx); err != nil {
			t.Fatal(err)
		}
		if err := server.fwd.AcceptRuleEvent(ctx, items[0]); err != nil {
			t.Fatal(err)
		}
		pending, err := db.RuleEvents(ctx, 10)
		if err != nil || len(pending) > 0 {
			t.Fatal("event not acknowledged", err)
		}
	}
	run := func(m int32, want string) {
		t.Helper()
		mode.Store(m)
		if _, err := db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := server.evaluateDueRules(ctx); err != nil {
			t.Fatal(err)
		}
		changes(want)
	}
	run(0, "firing")
	run(3, "")
	current, _, err := db.ListAlerts(ctx, store.AlertFilter{Source: "prometheus", Search: name})
	if err != nil || len(current) != 1 || current[0].Raw["value"] != "0.0" || current[0].ReceivedCount != 1 {
		t.Fatalf("unrefreshed alert sample: %+v / %v", current, err)
	}
	run(1, "")
	call("GET", "", nil, 200, &files)
	if len(files) != 1 || files[0].States[0].Firing != 1 || files[0].States[0].Error == "" || files[0].States[0].LastEvaluatedAt == nil {
		t.Fatalf("failed evaluation lost active state: %+v", files)
	}
	// Metadata-only updates preserve timers and do not duplicate notifications.
	path := "/" + saved.ID
	draft["updatedAt"], draft["name"] = saved.UpdatedAt, name+"-renamed"
	call("PUT", path, draft, 200, &saved)
	call("PUT", path, draft, 409, nil)
	if saved.States[0].Firing != 1 {
		t.Fatal("renaming cleared active state")
	}
	run(2, "resolved")
	run(0, "firing")
	_, _ = db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID)
	due, err := db.DueRuleChecks(ctx, 1)
	if err != nil || len(due) != 1 {
		t.Fatal("expected one due rule", err)
	}
	draft["updatedAt"], draft["enabled"] = saved.UpdatedAt, false
	call("PUT", path, draft, 200, &saved)
	if len(saved.States) > 0 {
		t.Fatal("disabled schedule was retained")
	}
	changes("resolved")
	if err := db.ApplyRuleCheck(ctx, due[0], time.Now(), time.Now(), "", []store.Alert{due[0].Instances[0].Alert}); err != nil {
		t.Fatal(err)
	}
	changes("")
	draft["updatedAt"], draft["enabled"] = saved.UpdatedAt, true
	call("PUT", path, draft, 200, &saved)
	run(0, "firing")
	call("DELETE", path, nil, 200, nil)
	changes("resolved")
	records, total, err := db.ListAlerts(ctx, store.AlertFilter{Source: "prometheus", Search: name})
	if err != nil || total != 1 || records[0].ReceivedCount != 6 || records[0].Status != "resolved" || records[0].EndsAt == nil {
		t.Fatalf("wrong alert lifecycle %+v / %d / %v", records, total, err)
	}

	// Simulate two replicas starting up together. The same pending instance must
	// survive a worker restart, then fire only once after its hold time elapses.
	group.Rules[0].For = "1s"
	delete(draft, "updatedAt")
	call("POST", "", draft, 200, &saved)
	start := func() {
		t.Helper()
		initial := queries.Load()
		workerCtx, stop := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Go(func() { server.runAlertRules(workerCtx) })
		wg.Go(func() { server.runAlertRules(workerCtx) })
		defer wg.Wait()
		defer stop()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			checks, err := db.DueRuleChecks(ctx, 4)
			if err != nil {
				t.Fatal(err)
			}
			if len(checks) == 0 && queries.Load() > initial {
				if queries.Load() != initial+1 {
					t.Fatal("multiple replicas evaluated the same interval")
				}
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("worker never evaluated rule")
	}
	start()
	call("GET", "", nil, 200, &files)
	if len(files) != 1 || files[0].States[0].Pending != 1 {
		t.Fatal("pending state was not persisted")
	}
	time.Sleep(time.Second)
	_, _ = db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID)
	start()
	if _, err := server.forwardRuleEvents(ctx); err != nil {
		t.Fatal(err)
	}
	call("GET", "", nil, 200, &files)
	if len(files) != 1 || files[0].States[0].Firing != 1 {
		t.Fatal("restart lost for timer")
	}
	call("DELETE", "/"+saved.ID, nil, 200, nil)
	changes("resolved")
}

// TestPostgresRuleSwitches 固定单条规则启停的契约：停用后不再求值、在途结果不写回、
// 已触发实例转恢复、文件停用再启用时保留开关、规则改名后开关被清理。
func TestPostgresRuleSwitches(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"example"},"value":[123,"0"]}]}}`)
	}))
	defer prom.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := box.Encrypt([]byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("SwitchTest%d", time.Now().UnixNano())
	ds, err := db.CreateDataSource(ctx, &store.DataSource{Name: name, Type: "prometheus", URL: prom.URL, AuthType: "bearer", SecretEnc: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_rule_files WHERE datasource_id=$1", ds.ID)
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_sources WHERE title LIKE $1", name+"%")
		_ = db.DeleteDataSource(ctx, ds.ID)
	}()
	server := &Server{store: db, box: box, fwd: alerts.NewForwarder(db, box)}
	router := ruleTestRouter(server, "alerts:view", "alerts:manage", "query:view")
	call := func(method, path string, input any, code int, dst any) {
		t.Helper()
		body, _ := json.Marshal(input)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/alert-rules"+path, bytes.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		if dst != nil {
			var out struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out.Data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 两条规则，验证停用其中一条不影响另一条。
	group := store.AlertRuleGroup{Name: "sw", Rules: []store.AlertRule{
		{Alert: name + "A", Expr: "up == 0"},
		{Alert: name + "B", Expr: "up == 0"},
	}}
	var saved store.AlertRuleFile
	call("POST", "", map[string]any{"name": name, "datasourceId": ds.ID, "enabled": true,
		"groups": []store.AlertRuleGroup{group}}, 200, &saved)
	if len(saved.States) != 2 {
		t.Fatalf("expected two scheduled rules, got %+v", saved.States)
	}
	drain := func() {
		t.Helper()
		items, err := db.RuleEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if err := server.fwd.AcceptRuleEvent(ctx, item); err != nil {
				t.Fatal(err)
			}
		}
	}
	evaluate := func() {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := server.evaluateDueRules(ctx); err != nil {
			t.Fatal(err)
		}
		drain()
	}
	evaluate()
	call("GET", "", nil, 200, &[]store.AlertRuleFile{})
	var files []store.AlertRuleFile
	call("GET", "", nil, 200, &files)
	if len(files) != 1 || len(files[0].Switches) != 0 {
		t.Fatalf("no switch rows should exist before any toggle: %+v", files)
	}
	if files[0].States[0].Firing != 1 || files[0].States[1].Firing != 1 {
		t.Fatalf("both rules should fire first: %+v", files[0].States)
	}

	// 停用 A：开关落库、A 的进度行被删、A 的已触发实例转恢复。
	switchPath := "/" + saved.ID + "/rules/sw/" + name + "A"
	call("PUT", switchPath, map[string]any{"enabled": false}, 200, &saved)
	if len(saved.Switches) != 1 || saved.Switches[0].Enabled || saved.Switches[0].Alert != name+"A" {
		t.Fatalf("switch not recorded: %+v", saved.Switches)
	}
	if len(saved.States) != 1 || saved.States[0].Alert != name+"B" {
		t.Fatalf("disabled rule should leave schedule: %+v", saved.States)
	}
	items, err := db.RuleEvents(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	resolved := 0
	for _, item := range items {
		if item.Alert.Status == "resolved" && item.Alert.Title == name+"A" {
			resolved++
		}
	}
	if resolved != 1 {
		t.Fatalf("disabling should enqueue one recovery for A, got %d of %#v", resolved, items)
	}
	drain()

	// 已停用的 A 不能出现在待求值队列里，B 照常。
	_, _ = db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID)
	due, err := db.DueRuleChecks(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range due {
		if c.Group == "sw" && c.Spec.Rule.Alert == name+"A" {
			t.Fatal("disabled rule was scheduled")
		}
	}

	// 在途结果不得把已停用的 A 重新点亮：拿停用前抓的 check 直接提交。
	stale := store.RuleCheck{FileID: saved.ID, DatasourceID: ds.ID, Group: "sw", Version: saved.UpdatedAt,
		Spec: store.RuleSpec{Interval: "1m", Rule: group.Rules[0]},
		Instances: []store.RuleInstance{{Alert: store.Alert{Source: "prometheus", Fingerprint: "stale", Status: "firing",
			Title: name + "A", Severity: "warning", StartsAt: time.Now().UTC()}}},
	}
	if err := db.ApplyRuleCheck(ctx, stale, time.Now().UTC(), time.Now().UTC().Add(time.Minute), "", nil); err != nil {
		t.Fatal(err)
	}
	var live int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM alert_rule_checks WHERE file_id=$1 AND alert_name=$2",
		saved.ID, name+"A").Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Fatal("stale result recreated a disabled rule's schedule")
	}

	// 单条规则停用后必须能被重新启用：停用会删掉 alert_rule_checks 行，
	// 若用该行判断规则是否存在，重新启用必然 404，且进度行不会补回来。
	call("PUT", switchPath, map[string]any{"enabled": true}, 200, &saved)
	if len(saved.Switches) != 0 {
		t.Fatalf("re-enable should clear the switch row: %+v", saved.Switches)
	}
	var restored int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_rule_checks
        WHERE file_id=$1 AND alert_name=$2`, saved.ID, name+"A").Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if restored != 1 {
		t.Fatalf("re-enable must restore the schedule row, got %d", restored)
	}
	if saved.States[0].Alert != name+"A" && saved.States[1].Alert != name+"A" {
		t.Fatalf("restored rule missing from states: %+v", saved.States)
	}
	_, _ = db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID)
	if _, err := server.evaluateDueRules(ctx); err != nil {
		t.Fatal(err)
	}
	drain()
	files = nil
	call("GET", "", nil, 200, &files)
	for _, st := range files[0].States {
		if st.Alert == name+"A" && st.LastEvaluatedAt == nil {
			t.Fatal("re-enabled rule was not evaluated")
		}
	}
	// 再次停用，后续断言仍按「A 处于停用」的前提继续。
	call("PUT", switchPath, map[string]any{"enabled": false}, 200, &saved)
	drain()

	// 文件停用再启用：单条开关必须保留。
	call("PUT", "/"+saved.ID, map[string]any{"name": name, "datasourceId": ds.ID, "enabled": false,
		"groups": []store.AlertRuleGroup{group}, "updatedAt": saved.UpdatedAt}, 200, &saved)
	if len(saved.Switches) != 1 || saved.Switches[0].Enabled {
		t.Fatalf("file toggle dropped rule switch: %+v", saved.Switches)
	}
	call("PUT", "/"+saved.ID, map[string]any{"name": name, "datasourceId": ds.ID, "enabled": true,
		"groups": []store.AlertRuleGroup{group}, "updatedAt": saved.UpdatedAt}, 200, &saved)
	if len(saved.Switches) != 1 || saved.Switches[0].Enabled || saved.Switches[0].Alert != name+"A" {
		t.Fatalf("rule switch lost across file re-enable: %+v", saved.Switches)
	}
	_, _ = db.Pool.Exec(ctx, "UPDATE alert_rule_checks SET next_at=now() WHERE file_id=$1", saved.ID)
	if _, err := server.evaluateDueRules(ctx); err != nil {
		t.Fatal(err)
	}
	drain()
	files = nil
	call("GET", "", nil, 200, &files)
	// 文件重新启用会为 YAML 里所有规则重建进度行，所以 A 也会出现在 States 里；
	// 但它从未被求值（LastEvaluatedAt 为空）且仍是停用状态，只有 B 在跑。
	if len(files) != 1 || len(files[0].Switches) != 1 || files[0].Switches[0].Enabled {
		t.Fatalf("switch should survive re-enable: %+v", files)
	}
	for _, st := range files[0].States {
		switch st.Alert {
		case name + "A":
			if st.LastEvaluatedAt != nil || st.Firing != 0 {
				t.Fatalf("disabled rule was evaluated after re-enable: %+v", st)
			}
		case name + "B":
			if st.LastEvaluatedAt == nil || st.Firing != 1 {
				t.Fatalf("enabled rule stopped evaluating: %+v", st)
			}
		default:
			t.Fatalf("unexpected rule in states: %+v", st)
		}
	}

	// 规则改名后开关记录不能留成孤儿。
	renamed := store.AlertRuleGroup{Name: "sw", Rules: []store.AlertRule{
		{Alert: name + "A2", Expr: "up == 0"},
		{Alert: name + "B", Expr: "up == 0"},
	}}
	call("PUT", "/"+saved.ID, map[string]any{"name": name, "datasourceId": ds.ID, "enabled": true,
		"groups": []store.AlertRuleGroup{renamed}, "updatedAt": saved.UpdatedAt}, 200, &saved)
	if len(saved.Switches) != 0 {
		t.Fatalf("orphan switch survived rename: %+v", saved.Switches)
	}
	var orphans int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM alert_rule_switches WHERE file_id=$1", saved.ID).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Fatalf("orphan rows left behind: %d", orphans)
	}

	// 不存在的规则要 404，不能静默成功。
	call("PUT", "/"+saved.ID+"/rules/sw/nope", map[string]any{"enabled": false}, 404, nil)
	call("PUT", "/"+saved.ID+"/rules/sw/"+name+"B", map[string]any{}, 400, nil)
	call("DELETE", "/"+saved.ID, nil, 200, nil)
	drain()
}

// TestRuleSwitchNameWithPercent 固定「规则名带 % 也能开关」。
//
// 原实现会对 c.Param 再做一次 url.PathUnescape，而 Gin 取 Param 时已经解码过，
// 于是 CPU%d 这样的名字被二次解码当成非法转义，报「告警名编码无效」；
// 更隐蔽的是含 %20 的名字会被解成空格，跟库里的原值对不上而查不到。
func TestRuleSwitchNameWithPercent(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	salt := fmt.Sprintf("Pct%d", time.Now().UnixNano())
	ds, err := db.CreateDataSource(ctx, &store.DataSource{Name: salt, Type: "prometheus", URL: "http://127.0.0.1:1", AuthType: "none"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_rule_files WHERE datasource_id=$1", ds.ID)
		_ = db.DeleteDataSource(ctx, ds.ID)
	}()
	server := &Server{store: db, box: box, fwd: alerts.NewForwarder(db, box)}
	router := ruleTestRouter(server, "alerts:view", "alerts:manage", "query:view")

	// 三种真实会遇到的写法：裸 %、%d 这种像是格式串、以及会被二次解码的 %20。
	names := []string{salt + "CPU%d高", salt + "%高", salt + "A%20B"}
	rules := make([]store.AlertRule, 0, len(names))
	for _, n := range names {
		rules = append(rules, store.AlertRule{Alert: n, Expr: "up == 0"})
	}
	var saved store.AlertRuleFile
	body, _ := json.Marshal(map[string]any{"name": salt, "datasourceId": ds.ID, "enabled": true,
		"groups": []store.AlertRuleGroup{{Name: "pct", Rules: rules}}})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/alert-rules", bytes.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("创建规则文件失败: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Data store.AlertRuleFile `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	saved = created.Data

	for _, n := range names {
		// 走与前端一致的编码方式：encodeURIComponent 对应 url.PathEscape。
		path := "/api/v1/alert-rules/" + saved.ID + "/rules/" + url.PathEscape("pct") + "/" + url.PathEscape(n)
		req := httptest.NewRequest("PUT", path, strings.NewReader(`{"enabled":false}`))
		w = httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("规则名 %q 开关失败: %d %s", n, w.Code, w.Body.String())
		}
		var out struct {
			Data store.AlertRuleFile `json:"data"`
		}
		if err = json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		// 开关必须精确落在这一条规则上，而不是被二次解码后落到别的名字。
		found := false
		for _, s := range out.Data.Switches {
			if s.Alert == n && !s.Enabled {
				found = true
			}
		}
		if !found {
			t.Fatalf("规则 %q 的停用记录没有落库: %+v", n, out.Data.Switches)
		}
	}
}
