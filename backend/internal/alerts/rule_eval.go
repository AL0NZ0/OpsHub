package alerts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"opshub/internal/datasource"
	"opshub/internal/store"
)

type CompiledRule struct {
	Interval            time.Duration
	hold, keep          time.Duration
	name                string
	labels, annotations map[string]ruleField
}

func CompileRule(spec store.RuleSpec) (*CompiledRule, error) {
	r := &CompiledRule{name: spec.Rule.Alert}
	var err error
	r.Interval, err = ruleDuration(spec.Interval, time.Minute)
	if err != nil || r.Interval < 10*time.Second || r.Interval > 24*time.Hour {
		return nil, errors.New("interval 应在 10s 至 1d 范围内")
	}
	if r.hold, err = ruleDuration(spec.Rule.For, 0); err != nil {
		return nil, fmt.Errorf("for：%w", err)
	}
	if r.keep, err = ruleDuration(spec.Rule.KeepFiringFor, 0); err != nil {
		return nil, fmt.Errorf("keep_firing_for：%w", err)
	}
	merged := map[string]string{}
	maps.Copy(merged, spec.Labels)
	maps.Copy(merged, spec.Rule.Labels)
	if r.labels, err = compileFields(merged); err != nil {
		return nil, err
	}
	if r.annotations, err = compileFields(spec.Rule.Annotations); err != nil {
		return nil, err
	}
	return r, nil
}

type RuleSample struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Value       string            `json:"value"`
	hash        string
}

// 向量中出现的每个序列都代表条件成立（包括 up == 0 返回的数值 0）。
// 查询失败、分片不完整、重写标签后产生重复实例均不得视为一次成功的空结果。
func (r *CompiledRule) Samples(res *datasource.PromQueryResult) ([]RuleSample, error) {
	if res == nil || res.ResultType != "vector" {
		return nil, errors.New("告警表达式需返回即时向量")
	}
	if len(res.Warnings) > 0 {
		return nil, errors.New("查询返回警告，结果可能不完整，请在数据查询页核对")
	}
	if len(res.Series) > 500 {
		return nil, errors.New("匹配超过 500 个实例，请先聚合或缩小选择范围")
	}
	samples := make([]RuleSample, 0, len(res.Series))
	seen := map[string]bool{}
	size := 0
	for _, series := range res.Series {
		if len(series.Points) != 1 {
			return nil, errors.New("即时向量样本不完整")
		}
		value := series.Points[0].V
		num, err := strconv.ParseFloat(value, 64)
		if err != nil || len(value) > 100 {
			return nil, errors.New("即时向量值不是有效数值")
		}
		labels := map[string]string{}
		n := 0
		for key, v := range series.Metric {
			if strings.ContainsRune(key, 0) || strings.ContainsRune(v, 0) {
				return nil, errors.New("样本标签包含空字符")
			}
			n += len(key) + len(v)
			if n > 16384 || len(series.Metric) > 128 {
				return nil, errors.New("样本标签过多或超过 16 KiB")
			}
			if key != "__name__" {
				labels[key] = v
			}
		}
		data := sampleData{series.Metric, num}
		if err := renderFields(r.labels, labels, data); err != nil {
			return nil, err
		}
		labels["alertname"] = r.name
		annotations := map[string]string{}
		if err := renderFields(r.annotations, annotations, data); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(labels)
		ann, _ := json.Marshal(annotations)
		size += len(raw) + len(ann)
		if len(raw)+len(ann) > 32<<10 || size > 2<<20 {
			return nil, errors.New("规则实例过大，请精简标签或注解")
		}
		h := sha256.Sum256(raw)
		hash := hex.EncodeToString(h[:])
		if seen[hash] {
			return nil, errors.New("覆盖标签后产生重复实例，请保留区分序列的标签")
		}
		seen[hash] = true
		samples = append(samples, RuleSample{labels, annotations, value, hash})
	}
	return samples, nil
}

func ruleLabels(data map[string]string) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		out[k] = v
	}
	return out
}

// Advance advances only one successfully evaluated rule. The fingerprint includes the file
// and group identity so separate alert files cannot resolve one another's instances.
func (r *CompiledRule) Advance(c *store.RuleCheck, now time.Time, samples []RuleSample) ([]store.Alert, error) {
	prev := make(map[string]store.RuleInstance, len(c.Instances))
	for _, i := range c.Instances {
		prev[i.Alert.Fingerprint] = i
	}
	next := make([]store.RuleInstance, 0, len(samples))
	var events []store.Alert
	for _, s := range samples {
		hash := sha256.Sum256([]byte(c.FileID + "\x00" + c.Group + "\x00" + s.hash))
		fp := hex.EncodeToString(hash[:])
		old, exists := prev[fp]
		delete(prev, fp)
		severity := s.Labels["severity"]
		if severity == "" {
			severity = "warning"
		}
		summary := s.Annotations["summary"]
		if summary == "" {
			summary = s.Annotations["description"]
		}
		a := store.Alert{
			Source: "prometheus", Fingerprint: fp, Status: "pending", Severity: severity,
			Title: r.name, Summary: summary, Labels: ruleLabels(s.Labels), Annotations: ruleLabels(s.Annotations), StartsAt: now,
			Raw: map[string]any{"ruleFileId": c.FileID, "group": c.Group, "alert": r.name, "value": s.Value, "datasourceId": c.DatasourceID},
		}
		if exists {
			a.StartsAt = old.Alert.StartsAt
		}
		if old.Alert.Status == "firing" {
			a.Status = "firing"
		} else if now.Sub(a.StartsAt) >= r.hold {
			a.Status = "firing"
			events = append(events, a)
		}
		next = append(next, store.RuleInstance{Alert: a})
	}
	for _, i := range prev {
		if i.Alert.Status != "firing" {
			continue
		}
		if i.ClearSince == nil {
			i.ClearSince = &now
		}
		if now.Sub(*i.ClearSince) < r.keep {
			next = append(next, i)
		} else {
			events = append(events, i.Resolved(now))
		}
	}
	// A changing label set with a long keep_firing_for can retain instances
	// across many evaluations. Reject an overflow without dropping live state.
	if len(next) > 1000 {
		return nil, errors.New("保留实例超过 1000 个，请缩短 keep_firing_for 或减少动态标签")
	}
	if len(next) > len(samples) {
		raw, err := json.Marshal(next)
		if err != nil || len(raw) > 6<<20 {
			return nil, errors.New("保留实例超过 6 MiB，请精简标签或缩短 keep_firing_for")
		}
	}
	c.Instances = next
	return events, nil
}
