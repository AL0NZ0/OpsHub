package alerts

import "testing"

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
			in:   "job=nginx instance=192.0.2.58:9100",
			want: map[string]string{"job": "nginx", "instance": "192.0.2.58:9100"},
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
		"ident": "192.0.2.58", "target_ident": "192.0.2.58", "event_id": "evt-1"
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
