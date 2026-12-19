package alerts

import (
	"strings"
	"testing"
	"time"

	"opshub/internal/store"
)

func mustSilence(t *testing.T, matchers ...string) *Silence {
	t.Helper()
	s, err := compileSilence("id", "维护窗口", time.Now().Add(time.Hour), matchers)
	if err != nil {
		t.Fatalf("compile %v: %v", matchers, err)
	}
	return s
}

func TestSilenceMatchesAllConditions(t *testing.T) {
	a := &store.Alert{
		Source: "prometheus", Title: "InstanceDown", Severity: "critical",
		Labels: map[string]any{"alertname": "InstanceDown", "instance": "10.0.0.1:9100", "job": "node"},
	}
	cases := []struct {
		matchers []string
		want     bool
	}{
		{[]string{`alertname="InstanceDown"`}, true},
		{[]string{`alertname="InstanceDown"`, `job="node"`}, true},
		// 一条不满足就不该命中：静默的条件是「且」，不是「或」。
		{[]string{`alertname="InstanceDown"`, `job="mysql"`}, false},
		// 缺省的 severity 标签由规范化补上，匹配器要能直接用它。
		{[]string{`severity="critical"`}, true},
		// source 也是规范化标签，便于一次性静默某个接入来源。
		{[]string{`source="prometheus"`}, true},
		{[]string{`instance=~"10\\.0\\.0\\..*"`}, true},
		{[]string{`alertname!="DiskFull"`}, true},
		{[]string{`alertname!="InstanceDown"`}, false},
	}
	for _, c := range cases {
		if got := mustSilence(t, c.matchers...).Matches(a); got != c.want {
			t.Errorf("%v matched=%v want %v", c.matchers, got, c.want)
		}
	}
}

// 一条静默里写多个条件串（例如 UI 里加了两行）应当合并成「且」。
func TestSilenceMultipleMatcherStrings(t *testing.T) {
	a := &store.Alert{Title: "High CPU", Severity: "warning", Labels: map[string]any{"cluster": "prod"}}
	if !mustSilence(t, `severity="warning"`, `cluster="prod"`).Matches(a) {
		t.Fatal("多个条件串应同时满足")
	}
	if mustSilence(t, `severity="warning"`, `cluster="dev"`).Matches(a) {
		t.Fatal("任一条件不满足即不该命中")
	}
}

func TestSilenceSetPicksEarliestExpiry(t *testing.T) {
	now := time.Now()
	a := &store.Alert{Title: "DiskFull", Labels: map[string]any{"alertname": "DiskFull"}}
	early, err := compileSilence("early", "先到期", now.Add(10*time.Minute), []string{`alertname="DiskFull"`})
	if err != nil {
		t.Fatal(err)
	}
	late, err := compileSilence("late", "后到期", now.Add(time.Hour), []string{`alertname="DiskFull"`})
	if err != nil {
		t.Fatal(err)
	}
	// 乱序传入也要稳定选中先到期的那条：详情页展示的就是它。
	got := SilenceSet{late, early}.Match(a)
	if got == nil || got.ID != "early" {
		t.Fatalf("应选中先到期的静默，实际 %+v", got)
	}
	if SilenceSet(nil).Match(a) != nil {
		t.Fatal("空集合不该命中")
	}
}

func TestCompileSilenceRejectsEmpty(t *testing.T) {
	if _, err := compileSilence("id", "", time.Now(), nil); err == nil {
		t.Fatal("没有匹配条件时应报错")
	}
	if _, err := compileSilence("id", "", time.Now(), []string{"  "}); err == nil {
		t.Fatal("空白匹配条件应报错")
	}
	if _, err := compileSilence("id", "", time.Now(), []string{`severity="`}); err == nil {
		t.Fatal("语法错误的匹配条件应报错")
	}
}

func TestValidateMatchersNormalizes(t *testing.T) {
	got, err := ValidateMatchers([]string{` severity = "critical" `, "team=sre", ` severity="critical" `})
	if err != nil {
		t.Fatal(err)
	}
	// 空格归一 + 去重：同一条件不该因为写法不同存成两条。
	if len(got) != 2 {
		t.Fatalf("应归一为两条条件，实际 %#v", got)
	}
	for _, s := range got {
		// 规范化后再解析一次必须得到相同的键和值，否则存进去的条件会变味。
		ms, err := parseMatchers(s)
		if err != nil || len(ms) != 1 {
			t.Fatalf("%q 规范化后无法解析: %v", s, err)
		}
		if strings.Contains(s, " ") {
			t.Fatalf("%q 仍含多余空格", s)
		}
	}
	if got[0] == got[1] {
		t.Fatalf("重复条件未去重: %#v", got)
	}
	for _, bad := range [][]string{nil, {""}, {`=~".*"`}, {`severity`}, {`severity=~"("`}} {
		if _, err := ValidateMatchers(bad); err == nil {
			t.Errorf("%#v 应校验失败", bad)
		}
	}
	tooMany := make([]string, 33)
	for i := range tooMany {
		tooMany[i] = `k` + string(rune('a'+i)) + `="v"`
	}
	if _, err := ValidateMatchers(tooMany); err == nil {
		t.Error("超过 32 个条件应报错")
	}
}

// TestSuppressedSkipsResolved 固定「恢复消息不受静默影响」这条规则。
// 这不是靠数据库能测出来的：真实环境里发送策略默认停用，通知走直转通道，
// 两条链路各写一遍状态判断时，只有直转那条会漏——正是线上暴露过的问题。
func TestSuppressedSkipsResolved(t *testing.T) {
	set := SilenceSet{mustSilence(t, `alertname="DiskFull"`)}
	firing := &store.Alert{Title: "DiskFull", Status: "firing"}
	resolved := &store.Alert{Title: "DiskFull", Status: "resolved"}

	if set.Suppressed(firing) == nil {
		t.Fatal("触发中的告警命中静默时应被拦下")
	}
	if set.Suppressed(resolved) != nil {
		t.Fatal("恢复事件不应被静默拦下，否则接收方会一直认为告警还在触发")
	}
}
