package alerts

import (
	"testing"

	"opshub/internal/store"
)

func TestParseKVString(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[string]string
	}{
		{
			name: "逗号分隔且值含空格",
			in:   "summary=CPU usage high,description=load above 90% for 5m",
			want: map[string]string{"summary": "CPU usage high", "description": "load above 90% for 5m"},
		},
		{
			name: "夜莺 tags 逗号分隔",
			in:   "cpu=high,region=bj",
			want: map[string]string{"cpu": "high", "region": "bj"},
		},
		{
			name: "空格分隔（无逗号）",
			in:   "job=nginx instance=192.0.2.10:9100",
			want: map[string]string{"job": "nginx", "instance": "192.0.2.10:9100"},
		},
		{
			name: "值内含逗号并回上一键",
			in:   "summary=disk full, please check,level=critical",
			want: map[string]string{"summary": "disk full,please check", "level": "critical"},
		},
		{
			name: "带点与短横线的键",
			in:   "k8s.namespace=default,node-role=worker",
			want: map[string]string{"k8s.namespace": "default", "node-role": "worker"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseKVString(c.in)
			if len(got) != len(c.want) {
				t.Fatalf("键数量不符: got=%v want=%v", got, c.want)
			}
			for k, v := range c.want {
				if gotStr, ok := got[k]; !ok || gotStr != v {
					t.Fatalf("键 %q 期望 %q，实际 %v (全部=%v)", k, v, got[k], got)
				}
			}
		})
	}
}

// TestParseNightingaleV6 用夜莺 v6 回调的真实扁平结构验证解析结果。
func TestParseNightingaleV6(t *testing.T) {
	body := []byte(`{
		"id": 0, "rule_id": 101, "rule_name": "HOST_CPU_HIGH",
		"datasource_id": 1, "cluster": "prod-k8s", "severity": 2, "status": "firing",
		"tags": "cpu=high,region=bj",
		"trigger_value": "0.92", "trigger_time": 1766030000,
		"annotations": "summary=CPU usage high",
		"ident": "192.0.2.10", "target_ident": "192.0.2.10", "event_id": "evt-1"
	}`)
	list, err := Parse("nightingale", body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("期望 1 条告警，实际 %d", len(list))
	}
	a := list[0]
	if a.Title != "HOST_CPU_HIGH" {
		t.Errorf("标题错误: %q", a.Title)
	}
	if a.Severity != "warning" {
		t.Errorf("严重度错误: %q", a.Severity)
	}
	if a.Status != "firing" {
		t.Errorf("状态错误: %q", a.Status)
	}
	if got := a.Labels["cpu"]; got != "high" {
		t.Errorf("tags 未解析: cpu=%v", got)
	}
	if got := a.Labels["cluster"]; got != "prod-k8s" {
		t.Errorf("cluster 未补进 labels: %v", got)
	}
	// 关键回归：annotations 的值含空格时必须完整保留。
	if got := a.Annotations["summary"]; got != "CPU usage high" {
		t.Errorf("annotations.summary 被截断: %q", got)
	}
	if got := a.Annotations["trigger_value"]; got != "0.92" {
		t.Errorf("trigger_value 丢失: %q", got)
	}
}

// TestParseNightingaleResolved 验证恢复事件被规范化为 resolved。
func TestParseNightingaleResolved(t *testing.T) {
	body := []byte(`{"rule_name":"HOST_CPU_HIGH","status":"resolved","severity":1,"event_id":"evt-2"}`)
	list, err := Parse("nightingale", body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if list[0].Status != "resolved" {
		t.Fatalf("期望 resolved，实际 %q", list[0].Status)
	}
	if list[0].EndsAt == nil {
		t.Fatalf("恢复事件应带结束时间")
	}
}

// TestParseNightingaleV6Recovered 用夜莺 v6 回调的真实结构验证恢复事件。
//
// 这是「夜莺恢复了、平台还显示触发中」的核心回归：v6 报文里 status 是 int 事件状态位
// （0），恢复与否只看 is_recovered。老实现把 status 当状态字符串，int 0 被判成 firing。
func TestParseNightingaleV6Recovered(t *testing.T) {
	body := []byte(`{
		"id": 995503, "hash": "d7bcb358d8ffbfffd5b0a401adf04523",
		"cate": "prometheus", "rule_id": 275, "rule_name": "消费者延迟告警",
		"cluster": "VictoriaMetrics", "group_name": "kafka", "severity": 1,
		"status": 0, "is_recovered": true,
		"tags": ["consumergroup=demo-cg", "topic=demo-topic", "instance=192.0.2.10:9100"],
		"annotations": {},
		"trigger_time": 1797920513, "first_trigger_time": 1797920000, "last_eval_time": 1797920543,
		"trigger_value": "43699961"
	}`)
	list, err := Parse("nightingale", body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	a := list[0]
	if a.Status != "resolved" {
		t.Fatalf("is_recovered=true 必须解析为 resolved，实际 %q", a.Status)
	}
	if a.EndsAt == nil {
		t.Fatalf("恢复事件应带结束时间")
	}
	// 恢复时间取 last_eval_time（夜莺文档口径）。
	if got, want := a.EndsAt.Unix(), int64(1797920543); got != want {
		t.Errorf("恢复时间应为 last_eval_time=%d，实际 %d", want, got)
	}
	// 连续告警的起始时间取 first_trigger_time，而不是每轮漂移的 trigger_time。
	if got, want := a.StartsAt.Unix(), int64(1797920000); got != want {
		t.Errorf("开始时间应为 first_trigger_time=%d，实际 %d", want, got)
	}
	// tags 字符串数组必须解析成维度标签，否则指纹失去区分度、字段过滤失效。
	for k, want := range map[string]string{
		"consumergroup": "demo-cg", "topic": "demo-topic", "instance": "192.0.2.10:9100",
	} {
		if got := a.Labels[k]; got != want {
			t.Errorf("labels[%s] 期望 %q，实际 %v", k, want, got)
		}
	}
	// 指纹用夜莺事件 hash：恢复事件才能命中触发事件那一行。
	if a.Fingerprint != "d7bcb358d8ffbfffd5b0a401adf04523" {
		t.Errorf("指纹应使用夜莺 hash，实际 %q", a.Fingerprint)
	}
}

// TestParseNightingaleV6Firing 确认未恢复事件的判定不受 int status 影响。
func TestParseNightingaleV6Firing(t *testing.T) {
	body := []byte(`{"rule_name":"网卡入方向丢包","status":0,"is_recovered":false,
		"tags":["device=eth0","instance=192.0.2.10:9100"],"hash":"aa11"}`)
	a := mustOne(t, "nightingale", body)
	if a.Status != "firing" {
		t.Fatalf("is_recovered=false 应为 firing，实际 %q", a.Status)
	}
	if a.EndsAt != nil {
		t.Errorf("触发事件不应带结束时间")
	}
}

// TestParseNightingaleV7 验证 v7 的 tags_json 与 is_recovered 组合。
func TestParseNightingaleV7(t *testing.T) {
	tagJSON := `"tags_json":{"ident":"host01","region":"cn-bj"}`
	recovered := mustOne(t, "nightingale",
		[]byte(`{"rule_name":"CPU 使用率过高","is_recovered":true,"status":0,`+tagJSON+`}`))
	if recovered.Status != "resolved" {
		t.Fatalf("v7 恢复事件应为 resolved，实际 %q", recovered.Status)
	}
	if recovered.Labels["ident"] != "host01" || recovered.Labels["region"] != "cn-bj" {
		t.Errorf("tags_json 未合并进 labels: %v", recovered.Labels)
	}
	firing := mustOne(t, "nightingale",
		[]byte(`{"rule_name":"CPU 使用率过高","is_recovered":false,"status":0,`+tagJSON+`}`))
	if firing.Status != "firing" {
		t.Fatalf("v7 触发事件应为 firing，实际 %q", firing.Status)
	}
}

// TestParseNightingaleStatusFallback 覆盖 is_recovered 缺失时的兜底：
// 字符串状态照常识别，int status 一律按触发处理（不能误判成恢复）。
func TestParseNightingaleStatusFallback(t *testing.T) {
	if a := mustOne(t, "nightingale", []byte(`{"rule_name":"r","status":"resolved"}`)); a.Status != "resolved" {
		t.Errorf("字符串 status=resolved 应识别为 resolved，实际 %q", a.Status)
	}
	if a := mustOne(t, "nightingale", []byte(`{"rule_name":"r","status":0}`)); a.Status != "firing" {
		t.Errorf("int status=0 且无 is_recovered 应为 firing，实际 %q", a.Status)
	}
	if a := mustOne(t, "nightingale", []byte(`{"rule_name":"r","is_recovered":1}`)); a.Status != "resolved" {
		t.Errorf("is_recovered=1 应识别为 resolved，实际 %q", a.Status)
	}
}

func mustOne(t *testing.T, source string, body []byte) *store.Alert {
	t.Helper()
	list, err := Parse(source, body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("期望 1 条告警，实际 %d", len(list))
	}
	return list[0]
}
