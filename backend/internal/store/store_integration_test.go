package store

import (
	"errors"
	"os"
	"testing"
	"time"
)

// 仅使用测试容器提供的全新数据库，不读取应用的 OPSHUB_DB_URL。
func TestPostgresClusterAndAlerts(t *testing.T) {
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
	list, err := db.ListClusters(ctx)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("expected empty list: %v %v", list, err)
	}
	cl, err := db.CreateCluster(ctx, &Cluster{Name: "fixture", Status: "online", KubeconfigEnc: []byte("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	old := *cl
	cl.NodeCount = 5
	if err := db.UpdateClusterStatus(ctx, cl); err != nil {
		t.Fatal(err)
	}
	old.Status = "offline"
	if err := db.UpdateClusterStatus(ctx, &old); err != nil {
		t.Fatal(err)
	}
	latest, err := db.GetCluster(ctx, cl.ID)
	if err != nil || latest.Status != "online" || latest.NodeCount != 5 {
		t.Fatalf("stale probe applied: %v %v", latest, err)
	}

	input := &Alert{
		Source: "generic", Fingerprint: "dedup", Status: "firing", Severity: "warning",
		Title: "service alert", StartsAt: time.Now(), Labels: map[string]any{"env": "demo"},
		Raw: map[string]any{"fixture": true},
	}
	a, err := db.UpsertAlert(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertAlert(ctx, input); err != nil {
		t.Fatal(err)
	}
	for _, compact := range []bool{false, true} {
		rows, total, err := db.ListAlerts(ctx, AlertFilter{Compact: compact, Search: "service", Limit: 10})
		if err != nil || total != 1 || len(rows) != 1 || rows[0].ReceivedCount != 2 || rows[0].Labels["env"] != "demo" || (rows[0].Raw == nil) != compact {
			t.Fatalf("compact=%v: rows=%+v total=%d err=%v", compact, rows, total, err)
		}
	}
	detail, err := db.GetAlert(ctx, a.ID)
	if err != nil || detail.Raw["fixture"] != true {
		t.Fatalf("expected original alert: %v %v", detail, err)
	}
}

// 两个独立连接池模拟不同副本。只操作一次性空库内创建的测试任务。
func TestPostgresAnsibleLease(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("use tests/postgres.sh")
	}
	ctx := t.Context()
	a, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	id, err := a.CreateJob(ctx, JobSpec{}, "lease-test")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		worker string
		job    Job
		ok     bool
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for worker, db := range map[string]*Store{"A": a, "B": b} {
		go func() {
			<-start
			j, ok, err := db.ClaimJob(ctx, worker)
			results <- result{worker, j, ok, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if !first.ok {
		first, second = second, first
	}
	if first.err != nil || second.err != nil || !first.ok || second.ok || first.job.ID != id {
		t.Fatalf("claim mismatch: %+v %+v", first, second)
	}
	owner, other := a, b
	if first.worker == "B" {
		owner, other = b, a
	}
	if n, err := other.RecoverStaleJobs(ctx); err != nil || n != 0 {
		t.Fatalf("live lease recovered: %d %v", n, err)
	}
	if ok, err := other.CancelJob(ctx, id); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	if live, cancel, err := owner.HeartbeatJob(ctx, id, first.worker); err != nil || !live || !cancel {
		t.Fatalf("heartbeat: %v %v %v", live, cancel, err)
	}
	if err := owner.FinishJob(ctx, id, first.worker, "cancelled", Report{}); err != nil {
		t.Fatal(err)
	}
	if j, err := other.Job(ctx, id); err != nil || j.State != "cancelled" {
		t.Fatalf("cancel result: %s %v", j.State, err)
	}
	id, err = a.CreateJob(ctx, JobSpec{}, "lease-test")
	if err != nil {
		t.Fatal(err)
	}
	if j, ok, err := a.ClaimJob(ctx, "A"); err != nil || !ok || j.ID != id {
		t.Fatalf("second claim: %v %v", ok, err)
	}
	if _, err := a.Pool.Exec(ctx, "UPDATE ansible_jobs SET lease_until=now()-interval '1 second' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if n, err := b.RecoverStaleJobs(ctx); err != nil || n != 1 {
		t.Fatalf("expired lease: %d %v", n, err)
	}
	if err := a.FinishJob(ctx, id, "A", "success", Report{}); err == nil {
		t.Fatal("late completion overwrote recovery")
	}
	if j, err := b.Job(ctx, id); err != nil || j.State != "failed" {
		t.Fatalf("recovery: %s %v", j.State, err)
	}
}

// 告警保留清理：过期告警与转发日志被删除，最近告警保留；系统设置默认值与更新生效。
func TestPostgresAlertRetention(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("use tests/postgres.sh")
	}
	ctx := t.Context()
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 系统设置：不存在时 seed，之后可更新
	if err := db.EnsureSetting(ctx, SettingAlertRetentionDays, "30"); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureSetting(ctx, SettingAlertRetentionDays, "99"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := db.GetSetting(ctx, SettingAlertRetentionDays); err != nil || !ok || v != "30" {
		t.Fatalf("ensure setting: %q %v %v", v, ok, err)
	}
	if err := db.SetSetting(ctx, SettingAlertRetentionDays, "15"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := db.GetSetting(ctx, SettingAlertRetentionDays); err != nil || !ok || v != "15" {
		t.Fatalf("set setting: %q %v %v", v, ok, err)
	}

	oldAlert, err := db.UpsertAlert(ctx, &Alert{
		Source: "generic", Fingerprint: "prune-old", Status: "firing", Severity: "warning",
		Title: "old alert", StartsAt: time.Now().AddDate(0, 0, -40), Labels: map[string]any{}, Raw: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE alert_sources SET last_seen_at=now()-interval '40 days' WHERE id=$1`, oldAlert.ID); err != nil {
		t.Fatal(err)
	}
	recent, err := db.UpsertAlert(ctx, &Alert{
		Source: "generic", Fingerprint: "prune-recent", Status: "firing", Severity: "info",
		Title: "recent alert", StartsAt: time.Now(), Labels: map[string]any{}, Raw: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 过期转发日志
	target, err := db.CreateAlertTarget(ctx, &AlertTarget{Name: "prune-test-target", URL: "http://127.0.0.1:1", Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	db.InsertForwardLog(ctx, target.ID, &oldAlert.ID, "alert", "success", 200, "")
	if _, err := db.Pool.Exec(ctx, `UPDATE alert_forward_logs SET created_at=now()-interval '40 days' WHERE target_id=$1`, target.ID); err != nil {
		t.Fatal(err)
	}

	deletedAlerts, deletedLogs, err := db.PruneAlerts(ctx, time.Now().AddDate(0, 0, -15))
	if err != nil {
		t.Fatal(err)
	}
	if deletedAlerts < 1 || deletedLogs < 1 {
		t.Fatalf("prune counts alerts=%d logs=%d", deletedAlerts, deletedLogs)
	}
	if _, err := db.GetAlert(ctx, oldAlert.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old alert should be deleted: %v", err)
	}
	if _, err := db.GetAlert(ctx, recent.ID); err != nil {
		t.Fatalf("recent alert should remain: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM alert_sources WHERE id=$1`, recent.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteAlertTarget(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
}
