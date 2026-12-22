package alerts

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"opshub/internal/store"
)

// Parse 把不同来源的告警报文规范化成统一的 Alert 列表。
// 支持：alertmanager（webhook v4）、nightingale（夜莺 v6/v7）、generic（统一模型）。
func Parse(source string, body []byte) ([]*store.Alert, error) {
	switch source {
	case "alertmanager":
		return parseAlertmanager(body)
	case "nightingale":
		return parseNightingale(body)
	case "generic":
		return parseGeneric(body)
	default:
		return nil, fmt.Errorf("不支持的告警来源 %q（支持 alertmanager / nightingale / generic）", source)
	}
}

func fingerprintOf(source, title string, labels map[string]any) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(source + "|" + title)
	for _, k := range keys {
		b.WriteString("|" + k + "=" + fmt.Sprint(labels[k]))
	}
	h := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(h[:])
}

func normalizeStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "resolved", "ok", "recovered", "recovery", "closed":
		return "resolved"
	case "firing", "alerting", "triggered", "critical", "":
		if strings.ToLower(strings.TrimSpace(s)) == "" {
			return "firing"
		}
		return "firing"
	default:
		return "firing"
	}
}

func normalizeSeverity(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "crit", "p0", "p1", "disaster", "fatal", "1", "emergency":
		return "critical"
	case "warning", "warn", "p2", "2", "high":
		return "warning"
	case "info", "notice", "p3", "3", "low", "4", "5":
		return "info"
	default:
		if s == "" {
			return "warning"
		}
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func parseTimeAny(v any) time.Time {
	switch t := v.(type) {
	case float64:
		// 秒或毫秒
		if t > 1e12 {
			return time.UnixMilli(int64(t))
		}
		return time.Unix(int64(t), 0)
	case json.Number:
		f, _ := t.Float64()
		return parseTimeAny(f)
	case string:
		if t == "" {
			return time.Time{}
		}
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return parseTimeAny(f)
		}
		if ts, err := time.Parse(time.RFC3339, t); err == nil {
			return ts
		}
		if ts, err := time.Parse("2006-01-02 15:04:05", t); err == nil {
			return ts
		}
	}
	return time.Time{}
}

func toStringMap(v any) map[string]any {
	out := map[string]any{}
	switch m := v.(type) {
	case map[string]any:
		for k, val := range m {
			out[k] = fmt.Sprint(val)
		}
	// 夜莺 v6/v7 的 tags 是 ["k=v", "k2=v2"] 形式的字符串数组，不是 map。
	// 漏掉这个分支会让维度标签（instance/host/pod/device…）全部丢失，
	// 直接后果是指纹失去区分度（同一规则的多台机器被合成一条）且字段过滤失效。
	case []any:
		for _, item := range m {
			addKV(out, fmt.Sprint(item))
		}
	case []string:
		for _, item := range m {
			addKV(out, item)
		}
	case string:
		s := strings.TrimSpace(m)
		if s == "" {
			return out
		}
		if strings.HasPrefix(s, "{") {
			var mm map[string]any
			if json.Unmarshal([]byte(s), &mm) == nil {
				for k, val := range mm {
					out[k] = fmt.Sprint(val)
				}
				return out
			}
		}
		for k, val := range parseKVString(s) {
			out[k] = val
		}
		if len(out) == 0 {
			out["message"] = s
		}
	}
	return out
}

// addKV 把单个 "k=v" 片段写进目标 map（供字符串数组形式的标签使用）。
// 数组里的元素本身就是一条完整标签，值里的 "=" 只按第一个切分，避免截断 base64/URL。
func addKV(out map[string]any, item string) {
	item = strings.TrimSpace(item)
	if item == "" {
		return
	}
	kv := strings.SplitN(item, "=", 2)
	if len(kv) != 2 {
		return
	}
	key := strings.TrimSpace(kv[0])
	if key == "" {
		return
	}
	out[key] = strings.TrimSpace(kv[1])
}

// kvSegmentRe 匹配串中「下一个 key=」的起始位置，用于在值含空格时不误切。
var kvSegmentRe = regexp.MustCompile(`([A-Za-z_][\w.\-]*)=`)

// parseKVString 解析夜莺/alertmanager 常见的一维标签串，支持 "k=v,k2=v2" 与 "k=v k2=v2"。
// 关键点：只有「看起来像下一个 key=」的位置才切分，值内部的空格与逗号原样保留，
// 避免 "summary=CPU usage high" 被切成 {"summary":"CPU"} 而丢掉后半段。
func parseKVString(s string) map[string]any {
	out := map[string]any{}
	// 有逗号/分号分隔时以此为准；不含 "=" 的片段（值里带了逗号）并回上一个键的值。
	if strings.ContainsAny(s, ",;") {
		lastKey := ""
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if kv := strings.SplitN(part, "=", 2); len(kv) == 2 {
				key := strings.TrimSpace(kv[0])
				if key == "" {
					continue
				}
				out[key] = strings.TrimSpace(kv[1])
				lastKey = key
			} else if lastKey != "" {
				out[lastKey] = fmt.Sprintf("%v,%s", out[lastKey], part)
			}
		}
		return out
	}
	// 无逗号时按 "key=" 出现的位置切分。
	locs := kvSegmentRe.FindAllStringSubmatchIndex(s, -1)
	for i, loc := range locs {
		key := s[loc[2]:loc[3]]
		valStart := loc[1]
		valEnd := len(s)
		if i+1 < len(locs) {
			valEnd = locs[i+1][0]
		}
		out[key] = strings.TrimSpace(s[valStart:valEnd])
	}
	return out
}

// ---------- Alertmanager ----------

func parseAlertmanager(body []byte) ([]*store.Alert, error) {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("解析 alertmanager 报文失败: %w", err)
	}
	var rawAlerts []any
	if arr, ok := root["alerts"].([]any); ok {
		rawAlerts = arr
	} else if _, ok := root["labels"]; ok {
		rawAlerts = []any{root}
	} else {
		return nil, fmt.Errorf("alertmanager 报文缺少 alerts 字段")
	}
	now := time.Now()
	var out []*store.Alert
	for _, item := range rawAlerts {
		am, ok := item.(map[string]any)
		if !ok {
			continue
		}
		labels := toStringMap(am["labels"])
		annotations := toStringMap(am["annotations"])
		title := str(am, "labels", "alertname")
		if title == "" {
			title = str(am, "annotations", "title")
		}
		summary := firstNonEmpty(annotations["summary"], annotations["description"], annotations["message"])
		status := normalizeStatus(firstNonEmpty(str(am, "status"), str(root, "status")))
		severity := normalizeSeverity(firstNonEmpty(labels["severity"], labels["level"]))
		fp := firstNonEmpty(str(am, "fingerprint"))
		if fp == "" {
			fp = fingerprintOf("alertmanager", title, labels)
		}
		starts := parseTimeAny(am["startsAt"])
		if starts.IsZero() {
			starts = now
		}
		var ends *time.Time
		if e := parseTimeAny(am["endsAt"]); !e.IsZero() && e.Year() > 1 {
			ends = &e
		}
		if ends == nil && status == "resolved" {
			t := now
			ends = &t
		}
		out = append(out, &store.Alert{
			Source: "alertmanager", Fingerprint: fp, Status: status, Severity: severity,
			Title: title, Summary: summary, Labels: labels, Annotations: annotations,
			StartsAt: starts, EndsAt: ends, Raw: am,
		})
	}
	return out, nil
}

func str(m map[string]any, keys ...string) string {
	cur := any(m)
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[k]
	}
	if cur == nil {
		return ""
	}
	if s, ok := cur.(string); ok {
		return s
	}
	return fmt.Sprint(cur)
}

func firstNonEmpty(vals ...any) string {
	for _, v := range vals {
		if v == nil {
			continue
		}
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return ""
}

// ---------- Nightingale（夜莺 n9e） ----------

// nightingaleStatus 判定夜莺事件是触发还是恢复。
//
// 夜莺 v6/v7 的原始字段语义（见 models.AlertCurEvent）：
//   - is_recovered：bool，true 表示恢复事件。这是唯一权威的恢复标志。
//   - status：int，事件状态（0 即「未恢复/正在触发」），**不是** firing/resolved 字符串。
//
// 老实现把 status 直接塞进 normalizeStatus，int 0 走默认分支被当成 firing，
// 于是所有恢复事件都被存成「触发中」——夜莺侧恢复了、平台还一直挂着。
//
// 这里按优先级判定：is_recovered（含 "1"/"true" 等兼容写法）→ 字符串类字段
// status/event_state/event_status → 兜底 firing。保留字符串分支是为了兼容
// 部分国产化定制版本和历史手工构造的 generic 风格报文。
func nightingaleStatus(m map[string]any) string {
	if v, ok := m["is_recovered"]; ok && v != nil {
		switch strings.ToLower(strings.TrimSpace(fmt.Sprint(v))) {
		case "true", "1", "yes", "on":
			return "resolved"
		case "false", "0", "no", "off":
			return "firing"
		}
	}
	if v, ok := m["isRecovered"]; ok && v != nil {
		switch strings.ToLower(strings.TrimSpace(fmt.Sprint(v))) {
		case "true", "1", "yes", "on":
			return "resolved"
		case "false", "0", "no", "off":
			return "firing"
		}
	}
	// 只接受字符串状态；int 的 status 是事件状态位，不能当 firing/resolved 解读。
	for _, key := range []string{"event_status", "event_state", "status"} {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return normalizeStatus(s)
		}
	}
	return "firing"
}

func parseNightingale(body []byte) ([]*store.Alert, error) {
	// 兼容：单个对象、对象数组、{"alerts": [...]}
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		var arr []map[string]any
		if err := json.Unmarshal(body, &arr); err != nil {
			return nil, fmt.Errorf("解析 nightingale 报文失败: %w", err)
		}
		return nightingaleItems(arr), nil
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("解析 nightingale 报文失败: %w", err)
	}
	if arr, ok := root["alerts"].([]any); ok {
		var items []map[string]any
		for _, a := range arr {
			if m, ok := a.(map[string]any); ok {
				items = append(items, m)
			}
		}
		return nightingaleItems(items), nil
	}
	return nightingaleItems([]map[string]any{root}), nil
}

func nightingaleItems(items []map[string]any) []*store.Alert {
	now := time.Now()
	out := make([]*store.Alert, 0, len(items))
	for _, m := range items {
		title := firstNonEmpty(m["rule_name"], m["alertname"], m["title"], m["rule"])
		labels := toStringMap(m["tags"])
		// 夜莺 v7 额外提供 tags_json（已经解析好的 map），优先级高于 tags 字符串数组。
		if extra, ok := m["tags_json"].(map[string]any); ok {
			for k, v := range extra {
				labels[k] = fmt.Sprint(v)
			}
		}
		if extra, ok := m["labels"].(map[string]any); ok {
			for k, v := range extra {
				labels[k] = fmt.Sprint(v)
			}
		}
		// 夜莺关键上下文字段补进 labels，便于检索与转发过滤
		for _, k := range []string{"cluster", "group_name", "rule_id", "datasource_id", "ident", "target_ident"} {
			if v, ok := m[k]; ok && v != nil && fmt.Sprint(v) != "" {
				if _, exists := labels[k]; !exists {
					labels[k] = fmt.Sprint(v)
				}
			}
		}
		annotations := toStringMap(m["annotations"])
		if v := firstNonEmpty(m["trigger_value"]); v != "" {
			annotations["trigger_value"] = v
		}
		summary := firstNonEmpty(annotations["summary"], annotations["description"], annotations["message"], m["summary"], m["description"])
		status := nightingaleStatus(m)
		sevRaw := firstNonEmpty(m["severity"], labels["severity"])
		severity := normalizeSeverity(sevRaw)
		// 指纹优先用夜莺事件的 hash：它由规则 ID + 维度标签算出，是夜莺自己
		// 判定「同一条告警」的依据（PagerDuty/JSM 关单也用它）。用它做指纹，
		// 恢复事件必然命中触发事件那一行，也不会因为平台侧标签解析调整而漂移。
		fp := firstNonEmpty(m["hash"], m["event_id"], m["fingerprint"])
		if fp == "" {
			fp = fingerprintOf("nightingale", title, labels)
		}
		// 连续告警要用 first_trigger_time 才算得准「已持续多久」，
		// trigger_time 是每轮新事件的触发时间，会随重复通知不断往后漂。
		starts := parseTimeAny(m["first_trigger_time"])
		if starts.IsZero() {
			starts = parseTimeAny(m["trigger_time"])
		}
		if starts.IsZero() {
			starts = parseTimeAny(m["startsAt"])
		}
		if starts.IsZero() {
			starts = now
		}
		var ends *time.Time
		if e := parseTimeAny(m["endsAt"]); !e.IsZero() {
			ends = &e
		}
		if ends == nil && status == "resolved" {
			// 夜莺文档：恢复事件用 last_eval_time 作为恢复时间。
			t := parseTimeAny(m["last_eval_time"])
			if t.IsZero() {
				t = now
			}
			ends = &t
		}
		out = append(out, &store.Alert{
			Source: "nightingale", Fingerprint: fp, Status: status, Severity: severity,
			Title: title, Summary: summary, Labels: labels, Annotations: annotations,
			StartsAt: starts, EndsAt: ends, Raw: m,
		})
	}
	return out
}

// ---------- Generic（统一模型） ----------

func parseGeneric(body []byte) ([]*store.Alert, error) {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("解析告警报文失败: %w", err)
	}
	if arr, ok := root["alerts"].([]any); ok {
		var items []map[string]any
		for _, a := range arr {
			if m, ok := a.(map[string]any); ok {
				items = append(items, m)
			}
		}
		return genericItems(items), nil
	}
	return genericItems([]map[string]any{root}), nil
}

func genericItems(items []map[string]any) []*store.Alert {
	now := time.Now()
	out := make([]*store.Alert, 0, len(items))
	for _, m := range items {
		title := firstNonEmpty(m["title"], m["alertname"], m["rule_name"])
		labels := toStringMap(m["labels"])
		if title != "" {
			if _, ok := labels["alertname"]; !ok {
				labels["alertname"] = title
			}
		}
		annotations := toStringMap(m["annotations"])
		summary := firstNonEmpty(m["summary"], annotations["summary"], annotations["description"], annotations["message"])
		status := normalizeStatus(firstNonEmpty(m["status"]))
		severity := normalizeSeverity(firstNonEmpty(m["severity"], labels["severity"]))
		fp := firstNonEmpty(m["fingerprint"])
		if fp == "" {
			fp = fingerprintOf("generic", title, labels)
		}
		starts := parseTimeAny(m["startsAt"])
		if starts.IsZero() {
			starts = now
		}
		var ends *time.Time
		if e := parseTimeAny(m["endsAt"]); !e.IsZero() {
			ends = &e
		}
		if ends == nil && status == "resolved" {
			t := now
			ends = &t
		}
		out = append(out, &store.Alert{
			Source: "generic", Fingerprint: fp, Status: status, Severity: severity,
			Title: title, Summary: summary, Labels: labels, Annotations: annotations,
			StartsAt: starts, EndsAt: ends, Raw: m,
		})
	}
	return out
}
