package alerts

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"opshub/internal/datasource"
	"opshub/internal/store"
)

const fixtureRules = `groups:
- name: availability
  interval: 30s
  labels:
    env: prod
    severity: warning
  rules:
    - alert: TargetDown
      expr: |
        up{job="example"} == 0
      for: 1m
      keep_firing_for: 30s
      labels:
        severity: critical
      annotations:
        summary: '{{ $labels.instance }} is down'
        description: '{{ $value | printf "%.2f" }} / {{ index $labels "job" }}'
`

func TestRuleYAMLRoundTrip(t *testing.T) {
	doc, err := ParseRuleYAML(fixtureRules)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	text, err := doc.YAML()
	if err != nil {
		t.Fatal(err)
	}
	doc2, err := ParseRuleYAML(text)
	if err != nil || !reflect.DeepEqual(doc, doc2) {
		t.Fatalf("round trip failed: %s / %v", text, err)
	}
	for _, bad := range []string{
		fixtureRules + "---\n" + fixtureRules, strings.Repeat("\n", 256<<10) + fixtureRules,
		strings.Replace(fixtureRules, "for: 1m", "fr: 1m", 1),
		strings.Replace(fixtureRules, "alert:", "record:", 1),
		strings.Replace(fixtureRules, "30s", "5s", 1),
		strings.Replace(fixtureRules, "env: prod", "alertname: prod", 1),
		strings.Replace(fixtureRules, "1m", "1s2m", 1),
		strings.Replace(fixtureRules, "1m", "366d", 1),
		strings.Replace(fixtureRules, "1m", "99999999999999999999999d", 1),
		strings.Replace(fixtureRules, "$labels.instance", "query \"up\"", 1),
		strings.Replace(fixtureRules, "$labels.instance", "printf \"%1000000s\" $labels.instance", 1),
		strings.Replace(fixtureRules, "$labels.instance", "printf $labels.format $value", 1),
		strings.Replace(fixtureRules, "$labels.instance", "range 1000 }}x{{ end", 1),
		strings.Replace(fixtureRules, "$labels.instance", "template \"alert\"", 1),
		strings.Replace(fixtureRules, "$labels.instance", "if $labels.instance", 1),
		strings.Replace(fixtureRules, "env: prod", "env: prod\n    env: test", 1),
		fixtureRules + "    - alert: TargetDown\n      expr: other",
		fixtureRules + "- name: availability\n  rules: [{alert: Other, expr: go}]",
	} {
		doc, err := ParseRuleYAML(bad)
		if err == nil && doc.Validate() == nil {
			t.Fatalf("accepted invalid config %s", bad[:min(len(bad), 1000)])
		}
	}
	if d, err := ruleDuration("1w1d1h30m1s500ms", 0); err != nil || d != 193*time.Hour+30*time.Minute+1500*time.Millisecond {
		t.Fatalf("duration %s err=%v", d, err)
	}
}

func testRuleInput(value string) *datasource.PromQueryResult {
	return &datasource.PromQueryResult{ResultType: "vector", Series: []datasource.PromSeries{{
		Metric: map[string]string{"__name__": "up", "instance": "node", "job": "example"},
		Points: []datasource.PromPoint{{V: value}},
	}}}
}

func TestRuleTransitions(t *testing.T) {
	doc, _ := ParseRuleYAML(fixtureRules)
	g := doc.Groups[0]
	check := store.RuleCheck{FileID: "file", Group: g.Name, Spec: store.RuleSpec{Rule: g.Rules[0], Interval: g.Interval, Labels: g.Labels}}
	rule, err := CompileRule(check.Spec)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := rule.Samples(testRuleInput("0"))
	if err != nil || len(hits) != 1 {
		t.Fatalf("zero value match lost: %v %v", hits, err)
	}
	hit := hits[0]
	if hit.Labels["severity"] != "critical" || hit.Labels["env"] != "prod" || hit.Labels["alertname"] != "TargetDown" || hit.Labels["__name__"] != "" || hit.Annotations["summary"] != "node is down" || hit.Annotations["description"] != "0.00 / example" {
		t.Fatalf("unexpected sample: %+v", hit)
	}
	now := time.Now()
	step := func(sec int, present bool, wantState, wantEvent string) []store.Alert {
		t.Helper()
		var matches []RuleSample
		if present {
			matches = hits
		}
		events, err := rule.Advance(&check, now.Add(time.Duration(sec)*time.Second), matches)
		if err != nil {
			t.Fatal(err)
		}
		if (wantState == "" && len(check.Instances) != 0) || (wantState != "" && (len(check.Instances) != 1 || check.Instances[0].Alert.Status != wantState)) {
			t.Fatalf("at %d s expected state %q, got %+v", sec, wantState, check.Instances)
		}
		if (wantEvent == "" && len(events) != 0) || (wantEvent != "" && (len(events) != 1 || events[0].Status != wantEvent)) {
			t.Fatalf("at %d s expected event %q, got %+v", sec, wantEvent, events)
		}
		return events
	}
	step(0, true, "pending", "")
	step(30, false, "", "")
	step(60, true, "pending", "")
	step(90, true, "pending", "")
	fired := step(120, true, "firing", "firing")[0]
	step(150, true, "firing", "")
	step(180, false, "firing", "")
	step(210, true, "firing", "")
	step(240, false, "firing", "")
	resolved := step(270, false, "", "resolved")[0]
	step(300, false, "", "")
	if fired.Fingerprint != resolved.Fingerprint || !resolved.StartsAt.Equal(now.Add(60*time.Second)) || resolved.EndsAt == nil || !resolved.EndsAt.Equal(now.Add(270*time.Second)) {
		t.Fatalf("invalid recovery %+v", resolved)
	}
}

func TestRuleInvalidResults(t *testing.T) {
	rule, err := CompileRule(store.RuleSpec{Rule: store.AlertRule{Alert: "Test", Labels: map[string]string{"instance": "all"}}})
	if err != nil {
		t.Fatal(err)
	}
	duplicate := testRuleInput("1")
	duplicate.Series = append(duplicate.Series, duplicate.Series[0])
	for _, res := range []*datasource.PromQueryResult{
		nil, duplicate, testRuleInput("string"), {ResultType: "scalar"},
		{ResultType: "vector", Warnings: []string{"partial response"}},
		{ResultType: "vector", Series: make([]datasource.PromSeries, 501)},
	} {
		if _, err := rule.Samples(res); err == nil {
			t.Fatal("invalid result treated as successful evaluation")
		}
	}
	if events, err := rule.Advance(&store.RuleCheck{}, time.Now(), []RuleSample{{Labels: map[string]string{"alertname": "Test"}}}); err != nil || len(events) != 1 {
		t.Fatal("default hold should fire immediately")
	}
}

func TestRuleRetentionBound(t *testing.T) {
	r := CompiledRule{keep: time.Hour}
	now := time.Now()
	c := store.RuleCheck{}
	for i := 0; i < 1000; i++ {
		c.Instances = append(c.Instances, store.RuleInstance{Alert: store.Alert{Status: "firing", Fingerprint: strconv.Itoa(i)}})
	}
	if events, err := r.Advance(&c, now, []RuleSample{{hash: "new"}}); err == nil || len(events) > 0 || len(c.Instances) != 1000 {
		t.Fatal("retention overflow changed the prior state")
	}
}
