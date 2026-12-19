package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/alerts"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func silenceTestRouter(s *Server, permissions ...string) *gin.Engine {
	router := gin.New()
	principal := &Principal{UserID: "00000000-0000-0000-0000-000000000001", Username: "tester", Perms: map[string]bool{}}
	for _, key := range permissions {
		principal.Perms[key] = true
	}
	s.registerAlertRouting(router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) }))
	return router
}

// 静默只读接口跟着 alerts:view，写接口必须要 alerts:manage。
func TestAlertSilencePermissions(t *testing.T) {
	const base = "/api/v1/alert-silences"
	call := func(r *gin.Engine, method, path, body string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, base+path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
	}
	viewer := silenceTestRouter(&Server{}, "alerts:view")
	call(viewer, "POST", "", `{"matchers":["a=b"],"minutes":10,"comment":"x"}`, 403)
	call(viewer, "DELETE", "/00000000-0000-0000-0000-000000000002", "", 403)

	// 没有任何告警权限时连列表都进不去。
	call(silenceTestRouter(&Server{}), "GET", "", "", 403)

	// 写权限的入参校验：注释必填、匹配器必须合法、时长有上下界。
	// 这些用例都在落地到数据库之前就返回 400，所以不需要真实 store。
	admin := silenceTestRouter(&Server{}, "alerts:view", "alerts:manage")
	for _, body := range []string{
		`{"matchers":["a=b"],"minutes":10}`,
		`{"matchers":[],"minutes":10,"comment":"x"}`,
		`{"matchers":[""],"minutes":10,"comment":"x"}`,
		`{"matchers":["a=b"],"comment":"x"}`,
		`{"matchers":["a=b"],"minutes":0,"comment":"x"}`,
		`{"matchers":["a=b"],"minutes":131400,"comment":"x"}`,
		`{"matchers":["a=b"],"minutes":10,"comment":"x","extra":1}`,
	} {
		call(admin, "POST", "", body, 400)
	}
}

// TestPostgresAlertSilences 用一次性数据库跑通「建 → 生效 → 到期 → 删除」以及调度链路的静默语义。
func TestPostgresAlertSilences(t *testing.T) {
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
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{store: db, box: box, fwd: alerts.NewForwarder(db, box)}
	router := silenceTestRouter(server, "alerts:view", "alerts:manage")
	call := func(method, path string, input any, code int, dst any) {
		t.Helper()
		var body []byte
		if input != nil {
			body, _ = json.Marshal(input)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/alert-silences"+path, bytes.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		if dst != nil {
			var resp struct {
				Data json.RawMessage `json:"data"`
			}
			if err = json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(resp.Data, dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer func() { _, _ = db.Pool.Exec(ctx, "DELETE FROM alert_silences") }()
	_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_silences")

	var created store.Silence
	call("POST", "", map[string]any{
		"matchers": []string{`severity = "critical" `, `alertname="DiskFull"`},
		"minutes":  30, "comment": "  磁盘清理窗口  ",
	}, 200, &created)
	if created.Comment != "磁盘清理窗口" || created.CreatedBy != "tester" || created.CreatedByID != "00000000-0000-0000-0000-000000000001" {
		t.Fatalf("静默未被规范化或未记录创建人: %+v", created)
	}
	// 匹配器要归一化后才落库，否则同一条件会存出多种写法。
	if len(created.Matchers) != 2 || created.Matchers[0] != `severity=critical` {
		t.Fatalf("匹配器未归一化: %#v", created.Matchers)
	}
	if d := time.Until(created.EndsAt); d < 29*time.Minute || d > 31*time.Minute {
		t.Fatalf("到期时间不符合 30 分钟预期: %v", d)
	}

	var list struct {
		Items  []store.Silence `json:"items"`
		Active int             `json:"active"`
	}
	call("GET", "", nil, 200, &list)
	if len(list.Items) != 1 || list.Active != 1 {
		t.Fatalf("列表或生效计数不对: %+v", list)
	}

	// 生效中的静默必须能被求值链路读到，并且只命中该命中的标签。
	set := server.fwd.LoadSilences(ctx)
	hit := &store.Alert{Title: "DiskFull", Severity: "critical", Labels: map[string]any{"alertname": "DiskFull"}}
	if set.Match(hit) == nil {
		t.Fatal("生效中的静默未命中目标告警")
	}
	miss := &store.Alert{Title: "DiskFull", Severity: "warning", Labels: map[string]any{"alertname": "DiskFull"}}
	if set.Match(miss) != nil {
		t.Fatal("级别不符的告警不该被静默")
	}

	// 到期后自动失效，不需要任何清理动作。
	past := time.Now().Add(-2 * time.Hour)
	future := time.Now().Add(-time.Hour)
	if _, err = db.Pool.Exec(ctx, `INSERT INTO alert_silences(matchers,starts_at,ends_at,comment,created_by)
		VALUES('{"alertname=expired"}',$1,$2,'已过期','tester')`, past, future); err != nil {
		t.Fatal(err)
	}
	items, err := db.ActiveSilences(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("过期静默不该出现在生效集合里: %+v", items)
	}

	// 未开始的计划静默同样不生效，但会出现在列表里。
	futureStart := time.Now().Add(time.Hour)
	if _, err = db.Pool.Exec(ctx, `INSERT INTO alert_silences(matchers,starts_at,ends_at,comment,created_by)
		VALUES('{"alertname=planned"}',$1,$2,'计划中','tester')`, futureStart, futureStart.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	call("GET", "", nil, 200, &list)
	if len(list.Items) != 3 || list.Active != 1 {
		t.Fatalf("列表应含前后未生效的静默: %+v", list)
	}
	// 计划中的静默在开始时间到达前不生效：列表里看得到，但 ActiveSilences 不含它。
	if items, _ = db.ActiveSilences(ctx, futureStart.Add(30*time.Minute)); len(items) != 1 || items[0].Comment != "计划中" {
		t.Fatalf("到达计划时间后应只剩计划中那条生效: %+v", items)
	}
	// 原本 30 分钟的那条在计划开始后已经到期，所以合计只应命中计划中的一条。
	if items, _ = db.ActiveSilences(ctx, time.Now()); len(items) != 1 || items[0].Comment != "磁盘清理窗口" {
		t.Fatalf("当前时刻应只有第一条生效: %+v", items)
	}

	// 显式起止时间也要能建，且起止倒置必须拒绝。
	var planned store.Silence
	call("POST", "", map[string]any{
		"matchers": []string{`cluster="prod"`}, "comment": "变更窗口",
		"startsAt": futureStart.Format(time.RFC3339), "endsAt": futureStart.Add(2 * time.Hour).Format(time.RFC3339),
	}, 200, &planned)
	if planned.StartsAt.Before(futureStart.Add(-time.Second)) {
		t.Fatalf("显式开始时间未生效: %+v", planned)
	}
	call("POST", "", map[string]any{
		"matchers": []string{`cluster="prod"`}, "comment": "倒置",
		"startsAt": futureStart.Format(time.RFC3339), "endsAt": futureStart.Add(-time.Hour).Format(time.RFC3339),
	}, 400, nil)
	call("POST", "", map[string]any{
		"matchers": []string{`cluster="prod"`}, "comment": "太长",
		"startsAt": futureStart.Format(time.RFC3339), "endsAt": futureStart.Add(100 * 24 * time.Hour).Format(time.RFC3339),
	}, 400, nil)

	// 删除后立即失效。
	call("DELETE", "/"+created.ID, nil, 200, nil)
	call("DELETE", "/"+created.ID, nil, 404, nil)
	call("DELETE", "/not-a-uuid", nil, 404, nil)

	// 清理只删已结束的，计划中的要留住。
	if n, err := db.PruneSilences(ctx, time.Now()); err != nil || n != 1 {
		t.Fatalf("清理应只删掉已过期的 1 条，实际 %d: %v", n, err)
	}
}

// TestPostgresAlertSilenceSuppressesDelivery 验证静默真的会把告警挡在分组之外。
func TestPostgresAlertSilenceSuppressesDelivery(t *testing.T) {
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
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	fwd := alerts.NewForwarder(db, box)
	server := &Server{store: db, box: box, fwd: fwd}

	// 打开发送策略并配一个站内接收者：这是唯一会产生分组的链路。
	userID := createSilenceTestUser(t, ctx, db)
	salt := fmt.Sprintf("silence-%d", time.Now().UnixNano())
	cfg := alerts.Routing{
		Route: alerts.Route{Receiver: "值班", GroupBy: &[]string{"alertname"}, Wait: "0s", Interval: "1s", Repeat: "1h"},
		Receivers: []alerts.Receiver{
			{Name: "值班", UserID: userID},
		},
	}
	if _, err = fwd.SavePolicy(ctx, &alerts.Policy{Enabled: true, Config: cfg}); err != nil {
		// 数据库是复用的，策略行可能已被之前的用例改过版本号，重新读一次再保存。
		if !errors.Is(err, alerts.ErrPolicyChanged) {
			t.Fatal(err)
		}
		p, err2 := fwd.LoadPolicy(ctx)
		if err2 != nil {
			t.Fatal(err2)
		}
		if _, err = fwd.SavePolicy(ctx, &alerts.Policy{Version: p.Version, Enabled: true, Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		// 停用策略并按名字清理本次造的数据。
		if p, err := fwd.LoadPolicy(ctx); err == nil {
			_, _ = fwd.SavePolicy(ctx, &alerts.Policy{Version: p.Version, Enabled: false, Config: alerts.DefaultRouting()})
		}
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_silences WHERE comment LIKE $1", salt+"%")
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_sources WHERE title LIKE $1", salt+"%")
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_inbox WHERE payload->'alerts'->0->'labels'->>'alertname' LIKE $1", salt+"%")
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_forward_logs WHERE recipient='静默规则'")
	})

	name := salt + "-DiskFull"
	firing := &store.Alert{
		Source: "generic", Fingerprint: name + "-fp", Status: "firing", Severity: "critical", Title: name,
		StartsAt: time.Now(), Labels: map[string]any{"alertname": name}, Annotations: map[string]any{},
	}
	// 先确认没有静默时这条告警会进分组。
	if _, err = fwd.Accept(ctx, firing); err != nil {
		t.Fatal(err)
	}
	var members int
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_batch_members m JOIN alert_sources a ON a.id=m.alert_id
		WHERE a.title=$1`, name).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members == 0 {
		t.Fatal("未静默时应加入分组")
	}

	// 建一条命中它的静默，再推一次。告警仍然会入组——这是刻意的：
	// 静默的判定点是「投递那一刻」，所以入组不应被拦住，否则 group_wait
	// 期间新增的静默就管不住已经在队列里等着发的通知。
	if _, err = server.store.CreateSilence(ctx, &store.Silence{
		Matchers: []string{`alertname="` + name + `"`}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: salt + "-维护", CreatedBy: "tester",
	}); err != nil {
		t.Fatal(err)
	}
	firing.Fingerprint = name + "-fp2"
	if _, err = fwd.Accept(ctx, firing); err != nil {
		t.Fatal(err)
	}
	// 真正要保证的是「发不出去」：flush 之后收件箱里不该出现这条告警，
	// 而转发日志里要留下 skipped 记录，否则用户无从判断是静默还是投递失败。
	if err = flushAllBatches(ctx, fwd); err != nil {
		t.Fatal(err)
	}
	var delivered int
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_inbox WHERE payload->'alerts'->0->'labels'->>'alertname'=$1`, name).Scan(&delivered); err != nil {
		t.Fatal(err)
	}
	if delivered != 0 {
		t.Fatalf("被静默的告警仍然被投递了 %d 次", delivered)
	}
	var skipped int
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_forward_logs l JOIN alert_sources a ON a.id=l.alert_id
		WHERE a.title=$1 AND l.status='skipped' AND l.recipient='静默规则'`, name).Scan(&skipped); err != nil {
		t.Fatal(err)
	}
	if skipped == 0 {
		t.Fatal("静默生效时应在转发日志留下 skipped 记录")
	}

	// 静默不应该把告警本身藏起来：列表和详情仍然可见，只是不发通知。
	var total int
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_sources WHERE title=$1`, name).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("静默不该影响告警入库，期望 2 条实际 %d", total)
	}

	// 恢复事件照常投递：静默只挡「新的打扰」，不掩盖结束信号。
	recovered := &store.Alert{
		Source: "generic", Fingerprint: name + "-fp", Status: "resolved", Severity: "critical", Title: name,
		StartsAt: time.Now(), EndsAt: ptrTime(time.Now()), Labels: map[string]any{"alertname": name}, Annotations: map[string]any{},
	}
	if _, err = fwd.Accept(ctx, recovered); err != nil {
		t.Fatal(err)
	}
	// 恢复通知按 group_interval 聚合发送（这里配的是 1s），等一个变更间隔再 flush，
	// 否则 due 还没到，会误判成「恢复事件被静默吞掉了」。
	time.Sleep(1200 * time.Millisecond)
	if err = flushAllBatches(ctx, fwd); err != nil {
		t.Fatal(err)
	}
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM alert_inbox WHERE payload->'alerts'->0->'labels'->>'alertname'=$1`, name).Scan(&delivered); err != nil {
		t.Fatal(err)
	}
	if delivered == 0 {
		t.Fatal("恢复事件不受静默影响，应该照常投递")
	}

	// 接口层也必须承认「恢复的事件不再被静默」：界面上给已恢复的告警标一个
	// 「已静默」，会和刚刚照常发出的恢复消息自相矛盾，排查的人只会更困惑。
	// 这条断言防的是 withSilences 又退回用 Match 判断。
	var resolvedID string
	if err = db.Pool.QueryRow(ctx, `SELECT id FROM alert_sources WHERE title=$1 AND status='resolved' LIMIT 1`, name).Scan(&resolvedID); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	// silenceTestRouter 只注册了告警治理相关的路由，详情路由单独补一条即可，
	// 这里要验的是 withSilences 的判定口径，不是路由表本身。
	detailRouter := silenceTestRouter(server, "alerts:view", "alerts:manage")
	detailRouter.GET("/api/v1/alerts/:id", server.getAlert)
	detailRouter.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/alerts/"+resolvedID, nil))
	if w.Code != 200 {
		t.Fatalf("读取告警详情失败: %d %s", w.Code, w.Body.String())
	}
	var detail struct {
		Data struct {
			Status  string                `json:"status"`
			Silence *alerts.ActiveSilence `json:"silence"`
		} `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Data.Status != "resolved" {
		t.Fatalf("期望读到已恢复的告警，实际状态 %q（响应 %s）", detail.Data.Status, w.Body.String())
	}
	if detail.Data.Silence != nil {
		t.Fatalf("已恢复的告警不应再显示静默标记，实际 %+v", *detail.Data.Silence)
	}
}

// flushAllBatches 把当前所有到期分组都处理掉，用于在测试里同步等待投递结果。
func flushAllBatches(ctx context.Context, fwd *alerts.Forwarder) error {
	for i := 0; i < 20; i++ {
		more, err := fwd.FlushOnce(ctx)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
	return errors.New("分组未能清空")
}

func ptrTime(t time.Time) *time.Time { return &t }

func createSilenceTestUser(t *testing.T, ctx context.Context, db *store.Store) string {
	t.Helper()
	name := fmt.Sprintf("silenceuser%d", time.Now().UnixNano())
	var id string
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users(username,password_hash,role_id,disabled)
		SELECT $1,'x',id,false FROM roles LIMIT 1 RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Pool.Exec(ctx, "DELETE FROM users WHERE id=$1", id) })
	return id
}

// TestPostgresAlertListHidesSilenced 锁住「列表默认不显示被静默的告警」这条行为。
//
// 三个容易写错的地方一起锁住：
//  1. 默认隐藏，showSilenced=1 时全部显示；
//  2. 分页和 total 必须是排除后的精确值——如果先取一页再在内存里剔除，
//     一页 2 条里被剔 1 条，用户只看得到 1 条且翻页会错位；
//  3. 已恢复的告警永远不算被静默（恢复消息不受静默），所以 status=resolved
//     时必须照常返回，不能被排除列表误伤成空列表。
func TestPostgresAlertListHidesSilenced(t *testing.T) {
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
	fwd := alerts.NewForwarder(db, box)
	server := &Server{store: db, box: box, fwd: fwd}

	salt := fmt.Sprintf("hide-%d", time.Now().UnixNano())
	// 三条会被同一组静默命中，一条不命中，一条已恢复但被静默命中。
	mk := func(suffix, status, alertname string) *store.Alert {
		return &store.Alert{
			Source: "generic", Fingerprint: salt + suffix, Status: status, Severity: "warning",
			Title: salt + suffix, StartsAt: time.Now(),
			Labels: map[string]any{"alertname": alertname, "case": suffix},
			Annotations: map[string]any{},
		}
	}
	t.Cleanup(func() {
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_sources WHERE title LIKE $1", salt+"%")
		_, _ = db.Pool.Exec(ctx, "DELETE FROM alert_silences WHERE comment LIKE $1", salt+"%")
	})
	// -keep 用另一个 alertname，故意落在静默范围之外。
	hit := salt + "-group"
	for _, a := range []*store.Alert{
		mk("-a", "firing", hit), mk("-b", "firing", hit), mk("-c", "firing", hit),
		mk("-keep", "firing", salt+"-other"),
		mk("-resolved", "resolved", hit),
	} {
		if _, err := db.UpsertAlert(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	// 静默只命中 alertname=salt-group- 开头的那批，-keep 故意不在范围内。
	if _, err := db.CreateSilence(ctx, &store.Silence{
		Matchers: []string{`alertname=~"` + salt + `-group"`}, StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), Comment: salt + "-隐藏验证", CreatedBy: "tester",
	}); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	principal := &Principal{UserID: "00000000-0000-0000-0000-000000000001", Username: "tester",
		Perms: map[string]bool{"alerts:view": true}}
	server.registerAlertRouting(router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) }))
	// /alerts 列表挂在 buildRouter 里，不在 registerAlertRouting 中，这里单独挂上。
	api := router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) })
	api.GET("/alerts", server.perm("alerts:view"), server.listAlerts)

	type listResp struct {
		Data struct {
			Items          []struct{ Title string } `json:"items"`
			Total          int                      `json:"total"`
			HiddenSilenced int                      `json:"hiddenSilenced"`
		} `json:"data"`
	}
	get := func(query string) listResp {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/alerts?search="+salt+query, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s returned %d: %s", query, w.Code, w.Body.String())
		}
		var out listResp
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 默认：5 条里 4 条被静默（3 条 firing + 1 条 resolved），只剩 -keep。
	// resolved 的那条虽然被静默条件命中，但恢复消息不受静默，不该被隐藏。
	def := get("")
	if def.Data.Total != 2 {
		t.Fatalf("默认应隐藏被静默的 firing 告警，期望剩 2 条（-keep 与被静默的已恢复告警），实际 %d: %v", def.Data.Total, def.Data.Items)
	}
	if def.Data.HiddenSilenced != 3 {
		t.Fatalf("应报告隐藏了 3 条 firing 告警，实际 %d", def.Data.HiddenSilenced)
	}
	for _, it := range def.Data.Items {
		if strings.HasSuffix(it.Title, "-a") || strings.HasSuffix(it.Title, "-b") || strings.HasSuffix(it.Title, "-c") {
			t.Fatalf("被静默的告警不该出现在默认列表里: %s", it.Title)
		}
	}

	// 打开开关：5 条全部显示。
	on := get("&showSilenced=1")
	if on.Data.Total != 5 {
		t.Fatalf("showSilenced=1 时应显示全部 5 条，实际 %d", on.Data.Total)
	}
	if on.Data.HiddenSilenced != 0 {
		t.Fatalf("显示已静默时不该报告隐藏数，实际 %d", on.Data.HiddenSilenced)
	}

	// 分页精确性：默认视图 total 是 2，取 limit=1 时第一页 1 条、offset=1 也只 1 条，
	// 不能出现「按 5 条算分页但只返回 2 条」的错位。
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/alerts?search="+salt+"&limit=1&offset=1", nil))
	if w.Code != 200 {
		t.Fatalf("分页请求失败 %d: %s", w.Code, w.Body.String())
	}
	var page2 listResp
	if err := json.Unmarshal(w.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if page2.Data.Total != 2 || len(page2.Data.Items) != 1 {
		t.Fatalf("分页应基于排除后的 total=2 计算，实际 total=%d len=%d", page2.Data.Total, len(page2.Data.Items))
	}

	// 已恢复筛选：被静默的 resolved 告警必须照常出现，不能被排除列表吃掉。
	resolved := get("&status=resolved")
	if resolved.Data.Total != 1 {
		t.Fatalf("选已恢复时应返回那条 resolved 告警，实际 %d: %v", resolved.Data.Total, resolved.Data.Items)
	}
	if !strings.HasSuffix(resolved.Data.Items[0].Title, "-resolved") {
		t.Fatalf("返回了错误的告警: %s", resolved.Data.Items[0].Title)
	}
}
