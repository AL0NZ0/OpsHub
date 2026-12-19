package store

import (
	"encoding/json"
	"testing"
	"time"
)

// TestSilenceCandidatesCarriesAllLabels 固定「预填带全标签」这个行为。
// 早先只取了 instance/cluster/job/namespace 四个键，结果在 k8s 告警上
// 只能带出 4 条，而且 cluster 这个键在 k8s 数据里根本不存在（用的是 k8s_cluster），
// 用户点「静默此告警」拿到的是一组匹配不到东西的条件。
func TestSilenceCandidatesCarriesAllLabels(t *testing.T) {
	a := &Alert{
		Title:  "Deployment可用副本不足",
		Status: "firing",
		Labels: map[string]any{
			"alertname": "Deployment可用副本不足", "severity": "warning",
			"k8s_cluster": "prod-online01", "namespace": "app-online01",
			"deployment": "data-platform-deploy", "pod": "web-0",
			"instance": "192.0.2.43:8443", "job": "kube-state-metrics",
			"category": "workload",
			// 下面这些必须被排除：带上它们等于静默一条不会再出现的告警。
			"uid": "9f8c-not-stable", "replica": "prometheus-k8s-0", "prometheus_replica": "prometheus-k8s-0",
		},
	}
	got := SilenceCandidates(a)

	want := map[string]bool{
		`alertname="Deployment可用副本不足"`:                 true,
		`severity="warning"`:                           true,
		`k8s_cluster="prod-online01"`:                    true,
		`namespace="app-online01"`:                     true,
		`deployment="data-platform-deploy"`: true,
		`pod="web-0"`:                                  true,
		`instance="192.0.2.43:8443"`:                 true,
		`job="kube-state-metrics"`:                     true,
		`category="workload"`:                          true,
	}
	seen := map[string]bool{}
	for _, s := range got {
		seen[s] = true
	}
	for expr := range want {
		if !seen[expr] {
			t.Errorf("缺少预填条件 %s，实际得到 %#v", expr, got)
		}
	}
	for _, banned := range []string{`uid=`, `replica="prometheus-k8s-0"`, `prometheus_replica=`} {
		for _, s := range got {
			if len(s) >= len(banned) && s[:len(banned)] == banned {
				t.Errorf("易变标签不该预填：%s", s)
			}
		}
	}
	// alertname 必须排在最前：用户第一眼要看到的是「静默哪条规则」。
	if len(got) == 0 || got[0] != `alertname="Deployment可用副本不足"` {
		t.Fatalf("alertname 应排在首位，实际 %#v", got)
	}
	// 顺序必须稳定，否则同一个告警每次打开表单条件顺序都在跳。
	again := SilenceCandidates(a)
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("预填顺序不稳定：第 %d 条 %q != %q", i, got[i], again[i])
		}
	}
}

// TestSilenceCandidatesEscapes 含引号/反斜线的标签值必须转义，
// 否则生成的表达式连 parseMatchers 都过不了。
func TestSilenceCandidatesEscapes(t *testing.T) {
	a := &Alert{
		Title:  "odd",
		Labels: map[string]any{"alertname": `say "hi"`, "path": `C:\tmp`},
	}
	got := SilenceCandidates(a)
	for _, want := range []string{`alertname="say \"hi\""`, `path="C:\\tmp"`} {
		found := false
		for _, s := range got {
			if s == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺少转义后的条件 %s，实际 %#v", want, got)
		}
	}
}

// TestSilenceCandidatesFallsBackToTitle 没有 alertname 标签时用标题补位，
// 否则用户只能靠别的条件去猜要静默哪条规则。
func TestSilenceCandidatesFallsBackToTitle(t *testing.T) {
	got := SilenceCandidates(&Alert{Title: "宿主机磁盘告警", Labels: map[string]any{"instance": "10.0.0.1:9100"}})
	if len(got) != 2 || got[0] != `alertname="宿主机磁盘告警"` {
		t.Fatalf("应用标题补 alertname 并排在首位，实际 %#v", got)
	}
}

// TestPermanentSilenceWindow 固定「永久静默」的语义。
// 用远期哨兵而不是 NULL 表示永久，好处是区间模型不变：求值、排序、列表全都照旧，
// 但必须保证它真的永久生效、且不会被清理任务当成过期数据删掉。
func TestPermanentSilenceWindow(t *testing.T) {
	s := &Silence{StartsAt: time.Now(), EndsAt: PermanentSilenceEnd}
	if !s.IsPermanent() {
		t.Fatal("ends_at 为哨兵值时应判定为永久")
	}
	// 一百年后仍要生效，这是「永久」的最低要求。
	if !s.Active(time.Now().AddDate(100, 0, 0)) {
		t.Fatal("永久静默在一百年后仍应生效")
	}
	if s.Active(s.StartsAt.Add(-time.Second)) {
		t.Fatal("开始时间之前不应生效")
	}
	// 普通静默不能被误判为永久。
	hour := &Silence{StartsAt: time.Now(), EndsAt: time.Now().Add(time.Hour)}
	if hour.IsPermanent() {
		t.Fatal("一小时静默不该判定为永久")
	}
	// 90 天（旧上限）也不能被误判。
	max := &Silence{StartsAt: time.Now(), EndsAt: time.Now().AddDate(0, 0, 90)}
	if max.IsPermanent() {
		t.Fatal("90 天静默不该判定为永久")
	}
}

// TestPermanentSilenceJSONAnyTimezone 锁住一个真实踩过的坑：哨兵不能落在年末最后一刻。
//
// pgx 扫描 timestamptz 返回的是本地时区时间。哨兵原先是 9999-12-31 23:59:59Z，
// 在 Asia/Shanghai(+08:00) 下变成 10000-01-01 07:59:59+08:00，年份 10000 超出
// Go time.Time.MarshalJSON 的 [0,9999]，序列化报 "year outside of range"。
// gin 已经先写出 200 状态码再 marshal，所以线上表现是「接口 200 但 body 为空」，
// 静默列表、静默创建全部拿不到数据，且没有任何错误日志指向哨兵。
//
// 这个测试在多个时区下序列化，任何跨年偏移都会当场暴露。
func TestPermanentSilenceJSONAnyTimezone(t *testing.T) {
	for _, offset := range []int{-12, -8, -5, 0, 5, 8, 9, 14} {
		zone := time.FixedZone("T", offset*3600)
		s := &Silence{
			ID: "s", Matchers: []string{`alertname="Perm"`}, Comment: "永久",
			StartsAt: time.Now().In(zone), EndsAt: PermanentSilenceEnd.In(zone),
			CreatedAt: time.Now().In(zone),
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("时区 %+d 下序列化失败（哨兵跨年？）: %v", offset, err)
		}
		// 反序列化回来还要能判定为永久，否则前端会显示成 9999 年那个日期。
		var back Silence
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("时区 %+d 下反序列化失败: %v", offset, err)
		}
		if !back.IsPermanent() {
			t.Fatalf("时区 %+d 下往返后丢失了永久标记: %s", offset, b)
		}
	}
}

// TestSilenceCandidatesKeepsOrderingStable 已在别处覆盖；这里只验证空标签不会 panic。
func TestSilenceCandidatesEmpty(t *testing.T) {
	if got := SilenceCandidates(&Alert{}); len(got) != 0 {
		t.Fatalf("没有标签也没有标题时不该产出条件，实际 %#v", got)
	}
}
