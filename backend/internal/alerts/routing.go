package alerts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Routing is the supported subset of an Alertmanager file. A receiver without
// channels is an explicit sink. Members reference other receivers, never URLs.
type Routing struct {
	Route     Route      `json:"route" yaml:"route"`
	Receivers []Receiver `json:"receivers" yaml:"receivers"`
}
type Receiver struct {
	Name         string    `json:"name" yaml:"name"`
	Members      []string  `json:"members,omitempty" yaml:"members,omitempty"`
	UserID       string    `json:"user_id,omitempty" yaml:"user_id,omitempty"`
	SendResolved *bool     `json:"send_resolved,omitempty" yaml:"send_resolved,omitempty"`
	Hooks        []Webhook `json:"webhook_configs,omitempty" yaml:"webhook_configs,omitempty"`
}
type Webhook struct {
	URL          string `json:"url" yaml:"url"`
	SendResolved *bool  `json:"send_resolved,omitempty" yaml:"send_resolved,omitempty"`
}
type Route struct {
	Receiver string            `json:"receiver,omitempty" yaml:"receiver,omitempty"`
	Matchers []string          `json:"matchers,omitempty" yaml:"matchers,omitempty"`
	Match    map[string]string `json:"-" yaml:"match,omitempty"`
	MatchRE  map[string]string `json:"-" yaml:"match_re,omitempty"`
	Continue bool              `json:"continue,omitempty" yaml:"continue,omitempty"`
	GroupBy  *[]string         `json:"group_by,omitempty" yaml:"group_by,omitempty"`
	Wait     string            `json:"group_wait,omitempty" yaml:"group_wait,omitempty"`
	Interval string            `json:"group_interval,omitempty" yaml:"group_interval,omitempty"`
	Repeat   string            `json:"repeat_interval,omitempty" yaml:"repeat_interval,omitempty"`
	Routes   []Route           `json:"routes,omitempty" yaml:"routes,omitempty"`
	checks   []matcher
}

func DefaultRouting() Routing {
	by := []string{"alertname"}
	return Routing{Route: Route{Receiver: "default", GroupBy: &by, Wait: "30s", Interval: "5m", Repeat: "4h"}, Receivers: []Receiver{{Name: "default"}}}
}

func ParseRouting(src string) (*Routing, error) {
	if len(src) > 256<<10 {
		return nil, errors.New("策略 YAML 不能超过 256 KiB")
	}
	dec := yaml.NewDecoder(strings.NewReader(src))
	dec.KnownFields(true)
	var cfg Routing
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("策略 YAML 格式错误或包含未支持的配置项，请检查 route 和 receivers（%s）", yamlHint(err))
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("每次只能导入一份策略文件")
	}
	return &cfg, cfg.Validate()
}

// Never echo scalar values from YAML errors (they may contain webhook tokens).
func yamlHint(err error) string {
	line := regexp.MustCompile(`line \d+(?:: field [\w.-]+)?`).FindString(err.Error())
	if line == "" {
		return "需要单个 YAML 对象"
	}
	return line
}

type matcher struct {
	key, op, value string
	re             *regexp.Regexp
}

func (m matcher) matches(labels map[string]string) bool {
	val := labels[m.key]
	equal := val == m.value
	if m.re != nil {
		equal = m.re.MatchString(val)
	}
	if m.op == "!=" || m.op == "!~" {
		return !equal
	}
	return equal
}

var matchPattern = regexp.MustCompile(`^\s*([a-zA-Z_][\w.:-]*|"([^"\\]|\\.)+")\s*(!=|=~|!~|=)\s*("(?:[^"\\]|\\.)*"|[^",\s{}=]+)\s*(,|$)`)

func parseMatchers(s string) ([]matcher, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	var out []matcher
	for len(s) > 0 {
		parts := matchPattern.FindStringSubmatch(s)
		if parts == nil {
			return nil, errors.New("匹配器格式应为 severity=\"critical\"，支持 =、!=、=~、!~")
		}
		m := matcher{key: parts[1], op: parts[3], value: parts[4]}
		for _, p := range []*string{&m.key, &m.value} {
			if strings.HasPrefix(*p, "\"") {
				v, err := strconv.Unquote(*p)
				if err != nil {
					return nil, errors.New("匹配器中有无效转义，请检查引号和反斜线")
				}
				*p = v
			}
		}
		if len(m.value) > 1024 {
			return nil, errors.New("匹配器值过长")
		}
		if strings.HasSuffix(m.op, "~") {
			re, err := regexp.Compile("^(?s:" + m.value + ")$")
			if err != nil {
				return nil, fmt.Errorf("字段 %s 的正则表达式无效", m.key)
			}
			m.re = re
		}
		out = append(out, m)
		s = strings.TrimSpace(s[len(parts[0]):])
	}
	if len(out) == 0 {
		return nil, errors.New("匹配器不可为空")
	}
	return out, nil
}

func (r *Receiver) silent() bool { return len(r.Members) == 0 && len(r.Hooks) == 0 && r.UserID == "" }
func (cfg *Routing) Receiver(name string) *Receiver {
	for i := range cfg.Receivers {
		if cfg.Receivers[i].Name == name {
			return &cfg.Receivers[i]
		}
	}
	return nil
}
func (cfg *Routing) Validate() error {
	if len(cfg.Receivers) == 0 || len(cfg.Receivers) > 200 {
		return errors.New("请配置 1 至 200 个接收者")
	}
	seen := map[string]bool{}
	for _, r := range cfg.Receivers {
		if r.Name == "" || strings.TrimSpace(r.Name) != r.Name || len(r.Name) > 128 || strings.ContainsAny(r.Name, "\r\n\t") || seen[r.Name] {
			return errors.New("接收者名称不能为空、重复、首尾含空格或超过 128 字节")
		}
		seen[r.Name] = true
		if len(r.Members) > 0 && (r.UserID != "" || len(r.Hooks) != 0 || r.SendResolved != nil) {
			return fmt.Errorf("组 %s 只能配置成员", r.Name)
		}
		used := map[string]bool{}
		for _, n := range r.Members {
			p := cfg.Receiver(n)
			if p == nil || p.silent() || len(p.Members) > 0 || used[n] {
				return fmt.Errorf("组 %s 的成员 %s 无效、重复或不是联系人", r.Name, n)
			}
			used[n] = true
		}
		if len(r.Hooks) > 8 {
			return errors.New("每个接收者最多配置 8 个 Webhook")
		}
		for _, wh := range r.Hooks {
			u, err := url.ParseRequestURI(wh.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || len(wh.URL) > 4096 || strings.Contains(wh.URL, "#") || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "secret") {
				return fmt.Errorf("%s 的 Webhook 须为 HTTP(S) 地址，不能含用户名密码或片段", r.Name)
			}
		}
	}
	if cfg.Route.Receiver == "" || cfg.Route.Continue {
		return errors.New("根路由须设置默认接收者，且不支持 continue")
	}
	count := 0
	var visit func(*Route, int) error
	visit = func(n *Route, depth int) error {
		count++
		if count > 200 || depth > 10 {
			return errors.New("最多支持 200 条路由和 10 层子路由")
		}
		if n.Receiver != "" && !seen[n.Receiver] {
			return fmt.Errorf("接收者 %s 不存在", n.Receiver)
		}
		if n.GroupBy != nil {
			keys := map[string]bool{}
			for _, key := range *n.GroupBy {
				if strings.TrimSpace(key) == "" || keys[key] || (key == "..." && len(*n.GroupBy) > 1) {
					return errors.New("分组标签不能重复或为空，... 只能单独使用")
				}
				keys[key] = true
			}
		}
		for key, s := range map[string]string{"group_wait": n.Wait, "group_interval": n.Interval, "repeat_interval": n.Repeat} {
			if s == "" {
				continue
			}
			d, err := ruleDuration(s, 0)
			if err != nil {
				return fmt.Errorf("%s %w", key, err)
			}
			if key != "group_wait" && d < time.Second {
				return fmt.Errorf("%s 最少为 1s", key)
			}
		}
		// Normalize legacy equality and regex maps once, so both editors see matchers.
		var converted []string
		for key, val := range n.Match {
			converted = append(converted, strconv.Quote(key)+"="+strconv.Quote(val))
		}
		for key, val := range n.MatchRE {
			converted = append(converted, strconv.Quote(key)+"=~"+strconv.Quote(val))
		}
		n.Match, n.MatchRE = nil, nil
		sort.Strings(converted)
		n.Matchers = append(n.Matchers, converted...)
		if depth == 0 && len(n.Matchers) > 0 {
			return errors.New("根路由不允许配置匹配器，请添加子路由")
		}
		n.checks = nil
		for _, s := range n.Matchers {
			ms, err := parseMatchers(s)
			if err != nil {
				return fmt.Errorf("路由 %d %w", count, err)
			}
			n.checks = append(n.checks, ms...)
			if len(n.checks) > 32 {
				return errors.New("每条路由最多 32 个匹配器")
			}
		}
		for i := range n.Routes {
			if err := visit(&n.Routes[i], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(&cfg.Route, 0)
}

type RouteMatch struct {
	Receiver   string   `json:"receiver"`
	Recipients []string `json:"recipients"`
	GroupBy    []string `json:"groupBy"`
	Wait       string   `json:"groupWait"`
	Interval   string   `json:"groupInterval"`
	Repeat     string   `json:"repeatInterval"`
}
type Preview struct {
	Matches    []RouteMatch `json:"matches"`
	Recipients []string     `json:"recipients"`
}

func allowsResolved(b *bool) bool { return b == nil || *b }
func (cfg *Routing) Expand(name string, resolved bool) []string {
	names := []string{name}
	out := []string{}
	r := cfg.Receiver(name)
	if r == nil {
		return out
	}
	if len(r.Members) > 0 {
		names = r.Members
	}
	for _, k := range names {
		p := cfg.Receiver(k)
		if p == nil || p.silent() {
			continue
		}
		if resolved {
			ok := p.UserID != "" && allowsResolved(p.SendResolved)
			for _, wh := range p.Hooks {
				ok = ok || allowsResolved(wh.SendResolved)
			}
			if !ok {
				continue
			}
		}
		out = append(out, k)
	}
	return out
}

func (cfg *Routing) Preview(labels map[string]string, status string) Preview {
	params := map[string]string{}
	for k, v := range labels {
		params[k] = v
	}
	params["status"] = status
	seen := map[string]bool{}
	out := Preview{Matches: []RouteMatch{}, Recipients: []string{}}
	var visit func(*Route, RouteMatch) bool
	visit = func(n *Route, cur RouteMatch) bool {
		for _, m := range n.checks {
			if !m.matches(params) {
				return false
			}
		}
		if n.Receiver != "" {
			cur.Receiver = n.Receiver
		}
		if n.GroupBy != nil {
			cur.GroupBy = *n.GroupBy
		}
		if n.Wait != "" {
			cur.Wait = n.Wait
		}
		if n.Interval != "" {
			cur.Interval = n.Interval
		}
		if n.Repeat != "" {
			cur.Repeat = n.Repeat
		}
		child := false
		for i := range n.Routes {
			if visit(&n.Routes[i], cur) {
				child = true
				if !n.Routes[i].Continue {
					break
				}
			}
		}
		if !child {
			cur.Recipients = cfg.Expand(cur.Receiver, status == "resolved")
			out.Matches = append(out.Matches, cur)
			for _, name := range cur.Recipients {
				if !seen[name] {
					seen[name] = true
					out.Recipients = append(out.Recipients, name)
				}
			}
		}
		return true
	}
	visit(&cfg.Route, RouteMatch{GroupBy: []string{}, Wait: "30s", Interval: "5m", Repeat: "4h"})
	return out
}

func cloneConfig(cfg *Routing) Routing {
	raw, _ := json.Marshal(cfg)
	var out Routing
	_ = json.Unmarshal(raw, &out)
	return out
}
