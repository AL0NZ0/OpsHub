package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	"opshub/internal/store"
)

type RuleDocument struct {
	Groups []store.AlertRuleGroup `json:"groups" yaml:"groups"`
}

// ParseRuleYAML uses strict decoding: a typo such as "fr" must not silently remove a hold time.
func ParseRuleYAML(input string) (RuleDocument, error) {
	var doc RuleDocument
	if len(input) > 256<<10 {
		return doc, errors.New("规则 YAML 不能超过 256 KiB")
	}
	d := yaml.NewDecoder(strings.NewReader(input))
	d.KnownFields(true)
	if err := d.Decode(&doc); err != nil {
		return doc, fmt.Errorf("规则 YAML 解析失败或包含不支持的字段（%s）", yamlHint(err))
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return doc, errors.New("只接受单份规则 YAML，请将所有规则组放在同一个 groups 下")
	}
	return doc, nil
}

func (doc RuleDocument) YAML() (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	if buf.Len() > 256<<10 {
		return "", errors.New("导出的规则 YAML 超过 256 KiB，请拆分规则文件")
	}
	return buf.String(), nil
}

var ruleDurationPart = regexp.MustCompile(`^([0-9]+)(ms|[ywdhms])`)
var ruleUnits = map[string]time.Duration{
	"y": 365 * 24 * time.Hour, "w": 7 * 24 * time.Hour, "d": 24 * time.Hour,
	"h": time.Hour, "m": time.Minute, "s": time.Second, "ms": time.Millisecond,
}

// Prometheus durations use integer components in descending unit order, including d, w and y.
func ruleDuration(s string, fallback time.Duration) (time.Duration, error) {
	const limit = 365 * 24 * time.Hour
	if s == "" {
		return fallback, nil
	}
	if s == "0" {
		return 0, nil
	}
	var d time.Duration
	prev := limit + 1
	for s != "" {
		part := ruleDurationPart.FindStringSubmatch(s)
		if part == nil {
			return 0, errors.New("时长须采用 30s、5m 或 1h30m 等格式")
		}
		n, err := strconv.ParseUint(part[1], 10, 64)
		unit := ruleUnits[part[2]]
		if err != nil || unit >= prev || n > uint64((limit-d)/unit) {
			return 0, errors.New("时长单位需按从大到小排列，总时长不能超过 365d")
		}
		d += time.Duration(n) * unit
		prev = unit
		s = s[len(part[0]):]
	}
	return d, nil
}

var ruleKey = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func checkRuleMap(m map[string]string, label bool) error {
	if len(m) > 64 {
		return errors.New("标签或注解不能超过 64 个")
	}
	for k, v := range m {
		if len(k) > 128 || !ruleKey.MatchString(k) || (label && (k == "alertname" || strings.HasPrefix(k, "__"))) {
			return fmt.Errorf("标签或注解名称 %q 无效或保留", k)
		}
		if len(v) > 4096 || strings.ContainsRune(v, 0) {
			return fmt.Errorf("字段 %s 含空字符或超过 4 KiB", k)
		}
	}
	return nil
}

func validRuleName(s string) bool {
	return s != "" && len(s) <= 200 && s == strings.TrimSpace(s) && !strings.ContainsAny(s, "\r\n\x00")
}

func (doc RuleDocument) Validate() error {
	if len(doc.Groups) < 1 || len(doc.Groups) > 20 {
		return errors.New("每份文件需包含 1–20 个规则组")
	}
	if raw, err := json.Marshal(doc); err != nil || len(raw) > 512<<10 {
		return errors.New("规则文件过大，请拆分后提交")
	}
	groups := map[string]bool{}
	count := 0
	for _, g := range doc.Groups {
		if !validRuleName(g.Name) || groups[g.Name] {
			return fmt.Errorf("组名 %q 无效或重复", g.Name)
		}
		groups[g.Name] = true
		if len(g.Rules) == 0 {
			return fmt.Errorf("组 %s 至少需要一条规则", g.Name)
		}
		count += len(g.Rules)
		if count > 100 {
			return errors.New("每份文件最多包含 100 条告警规则")
		}
		if err := checkRuleMap(g.Labels, true); err != nil {
			return fmt.Errorf("%s：%w", g.Name, err)
		}
		names := map[string]bool{}
		for _, r := range g.Rules {
			if !validRuleName(r.Alert) || names[r.Alert] {
				return fmt.Errorf("组 %s 中的告警名 %q 无效或重复", g.Name, r.Alert)
			}
			names[r.Alert] = true
			if strings.TrimSpace(r.Expr) == "" || len(r.Expr) > 16384 || strings.ContainsRune(r.Expr, 0) {
				return fmt.Errorf("%s / %s 的 PromQL 不能为空、含空字符或超过 16 KiB", g.Name, r.Alert)
			}
			if err := checkRuleMap(r.Labels, true); err != nil {
				return fmt.Errorf("%s / %s：%w", g.Name, r.Alert, err)
			}
			if err := checkRuleMap(r.Annotations, false); err != nil {
				return fmt.Errorf("%s / %s：%w", g.Name, r.Alert, err)
			}
			spec := store.RuleSpec{Interval: g.Interval, Labels: g.Labels, Rule: r}
			if _, err := CompileRule(spec); err != nil {
				return fmt.Errorf("%s / %s：%w", g.Name, r.Alert, err)
			}
		}
	}
	return nil
}
