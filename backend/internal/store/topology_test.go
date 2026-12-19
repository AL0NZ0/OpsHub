package store

import (
	"errors"
	"os"
	"testing"
	"time"
)

// 拓扑配置的乐观锁 + 状态翻转事件幂等，只有真实 Postgres 才能验证 SQL 行为。
func TestPostgresTopologyDocAndEvents(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cl, err := db.CreateCluster(ctx, &Cluster{Name: "topo-fixture", Status: "online", KubeconfigEnc: []byte("fixture")})
	if err != nil {
		t.Fatal(err)
	}

	// 从未保存过：返回空文档、version 0，不算错误。
	doc, err := db.GetTopology(ctx, cl.ID)
	if err != nil || doc.Version != 0 || len(doc.Nodes) != 0 || doc.Positions == nil {
		t.Fatalf("empty doc wrong: %+v err=%v", doc, err)
	}

	// 首次保存 version=0 → 落成 version 1；再用 version 0 保存必须冲突（两个标签页抢新）。
	doc.Nodes = []TopologyNode{{ID: "gw", Name: "Gateway", Role: "网关"}}
	doc.Positions = map[string]TopologyPos{"gw": {X: 10, Y: 20}}
	saved, err := db.SaveTopology(ctx, cl.ID, doc, "alice")
	if err != nil || saved.Version != 1 || saved.UpdatedBy != "alice" || saved.UpdatedAt == nil {
		t.Fatalf("first save wrong: %+v err=%v", saved, err)
	}
	stale := NewEmptyTopologyDoc() // version 0
	stale.Nodes = []TopologyNode{{ID: "other", Name: "Other", Role: "业务组件"}}
	if _, err := db.SaveTopology(ctx, cl.ID, stale, "bob"); !errors.Is(err, ErrConflict) {
		t.Fatalf("version 0 after insert should conflict, got %v", err)
	}

	// version=1 的更新成功并自增到 2；再拿 version=1 覆盖要冲突。
	doc.Version = saved.Version
	doc.Nodes = append(doc.Nodes, TopologyNode{ID: "db", Name: "Database", Role: "数据库"})
	stale2 := *doc
	saved2, err := db.SaveTopology(ctx, cl.ID, doc, "bob")
	if err != nil || saved2.Version != 2 {
		t.Fatalf("second save wrong: %+v err=%v", saved2, err)
	}
	if _, err := db.SaveTopology(ctx, cl.ID, &stale2, "carol"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version should conflict, got %v", err)
	}

	// 读回来的文档字段完整、version 对齐。
	got, err := db.GetTopology(ctx, cl.ID)
	if err != nil || got.Version != 2 || len(got.Nodes) != 2 || got.UpdatedBy != "bob" || got.Positions["gw"].X != 10 {
		t.Fatalf("reloaded doc wrong: %+v err=%v", got, err)
	}

	// 事件幂等：首次是基线（from 为空，不计翻转），同状态不重复写，翻转才写新行。
	prev, changed, err := db.RecordTopologyState(ctx, cl.ID, "gw", "Gateway", "ok")
	if err != nil || !changed || prev != "" {
		t.Fatalf("baseline event wrong: prev=%q changed=%v err=%v", prev, changed, err)
	}
	prev, changed, err = db.RecordTopologyState(ctx, cl.ID, "gw", "Gateway", "ok")
	if err != nil || changed || prev != "ok" {
		t.Fatalf("same status must not insert: prev=%q changed=%v err=%v", prev, changed, err)
	}
	prev, changed, err = db.RecordTopologyState(ctx, cl.ID, "gw", "Gateway", "bad")
	if err != nil || !changed || prev != "ok" {
		t.Fatalf("flip ok->bad wrong: prev=%q changed=%v err=%v", prev, changed, err)
	}
	prev, changed, err = db.RecordTopologyState(ctx, cl.ID, "gw", "Gateway", "ok")
	if err != nil || !changed || prev != "bad" {
		t.Fatalf("flip bad->ok wrong: prev=%q changed=%v err=%v", prev, changed, err)
	}

	events, err := db.ListTopologyEvents(ctx, cl.ID, time.Now().Add(-time.Hour), 100)
	if err != nil || len(events) != 3 {
		t.Fatalf("expected 3 events, got %d err=%v", len(events), err)
	}
	if events[0].From != "bad" || events[0].To != "ok" || events[2].From != "" || events[2].To != "ok" {
		t.Fatalf("event order/content wrong: %+v", events)
	}
	// since 过滤与 limit 生效。
	if list, err := db.ListTopologyEvents(ctx, cl.ID, time.Now().Add(time.Hour), 100); err != nil || len(list) != 0 {
		t.Fatalf("since filter wrong: %v %v", list, err)
	}
	if list, err := db.ListTopologyEvents(ctx, cl.ID, time.Now().Add(-time.Hour), 2); err != nil || len(list) != 2 {
		t.Fatalf("limit wrong: %v %v", list, err)
	}
	// 另一个节点与另一集群互不串扰。
	if _, changed, err := db.RecordTopologyState(ctx, cl.ID, "db", "Database", "ok"); err != nil || !changed {
		t.Fatalf("other node baseline wrong: %v %v", changed, err)
	}
	if list, _ := db.ListTopologyEvents(ctx, cl.ID, time.Now().Add(-time.Hour), 100); len(list) != 4 || list[0].NodeID != "db" {
		t.Fatalf("node event isolation wrong: %+v", list)
	}
	// 非 UUID 的集群 ID 直接拒绝，不做无效查询。
	if _, err := db.GetTopology(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid uuid should be ErrNotFound, got %v", err)
	}
	if _, err := db.SaveTopology(ctx, cl.ID, NewEmptyTopologyDoc(), ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("empty doc with version 0 on existing row should conflict, got %v", err)
	}
}
