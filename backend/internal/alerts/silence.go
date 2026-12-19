package alerts

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"opshub/internal/store"
)

// Silence 是求值期间使用的静默视图：匹配器已编译，区间已归一为时间。
// 与 store.Silence 分开，避免 alerts 包为了求值反复解析字符串匹配器。
type Silence struct {
	ID      string
	Reason  string
	Expires time.Time
	checks  []matcher
}

// compileSilence 把可读的匹配器字符串（severity="critical"）编译成 matcher。
// 语法刻意与发送策略共用一套，用户能从发送策略里直接复制条件过来。
func compileSilence(id, comment string, endsAt time.Time, matchers []string) (*Silence, error) {
	var checks []matcher
	for _, s := range matchers {
		ms, err := parseMatchers(s)
		if err != nil {
			return nil, err
		}
		checks = append(checks, ms...)
	}
	if len(checks) == 0 {
		return nil, errors.New("静默至少要有一个匹配条件")
	}
	return &Silence{ID: id, Reason: comment, Expires: endsAt, checks: checks}, nil
}

// matches 采用「全部条件都要满足」的语义，与发送策略里一条路由的匹配器一致。
func (s *Silence) matches(labels map[string]string) bool {
	for _, m := range s.checks {
		if !m.matches(labels) {
			return false
		}
	}
	return true
}

// Matches 用告警自身的通知标签判断是否命中，供接口层渲染「已被静默」。
func (s *Silence) Matches(a *store.Alert) bool { return s.matches(notificationLabels(a)) }

// SilenceSet 是一批已生效的静默，按到期时间排序。
type SilenceSet []*Silence

type silenceSnapshot struct {
	set SilenceSet
	at  time.Time
}

// Match 返回命中该告警且最先到期的静默，没有则返回 nil。
// 这里自己挑最早到期的一条而不是取第一条命中：调用方可能是未排序的集合，
// 详情页要展示的始终是「最先失效的那条」，不能依赖传入顺序。
func (set SilenceSet) Match(a *store.Alert) *Silence {
	if len(set) == 0 {
		return nil
	}
	labels := notificationLabels(a)
	var best *Silence
	for _, s := range set {
		if !s.matches(labels) {
			continue
		}
		if best == nil || s.Expires.Before(best.Expires) {
			best = s
		}
	}
	return best
}

// Suppressed 判断这条告警当前是否应当被拦下不发通知，返回命中的静默。
//
// 两条投递链路（策略模式 flushBatch、直转模式 Dispatch）都必须经过这里，
// 否则口径必然分叉：早先 Dispatch 漏了状态判断，导致「策略停用时恢复消息也被吞」。
// 把「恢复事件不静默」这条规则收在一个函数里，是唯一能防止它再分叉的做法。
//
// 恢复事件不受静默影响：静默挡的是「新的打扰」，吞掉结束信号会让接收方
// 一直以为这些告警还在触发。
func (set SilenceSet) Suppressed(a *store.Alert) *Silence {
	if a.Status != "firing" {
		return nil
	}
	return set.Match(a)
}

// LoadSilences 读取当前生效的静默并编译。任何一条编译失败都直接跳过：
// 静默是尽力而为的降噪手段，不应该因为一条历史脏数据让整批通知发不出去。
func (f *Forwarder) LoadSilences(ctx context.Context) SilenceSet {
	items, err := f.store.ActiveSilences(ctx, time.Now())
	if err != nil {
		return nil
	}
	out := make(SilenceSet, 0, len(items))
	for _, item := range items {
		s, err := compileSilence(item.ID, item.Comment, item.EndsAt, item.Matchers)
		if err != nil {
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Expires.Before(out[j].Expires) })
	return out
}

// silenceCacheTTL 是静默快照的最长存活时间。
// flushBatch 每秒可能处理很多分组，逐个读库没必要；但也不能缓存太久，
// 否则用户点了「静默」要等半天才生效，第一反应是「这个功能坏了」。
const silenceCacheTTL = 3 * time.Second

// silences 返回可复用的静默快照。缓存未过期就直接用，过期才回源。
// 只缓存成功读取的结果：读库失败时宁可每次都重试，也不要拿空集合当作
// 「当前没有任何静默」——那会导致本该静音的告警被照常发出去。
func (f *Forwarder) silences(ctx context.Context) SilenceSet {
	if set, ok := f.silence.Load().(silenceSnapshot); ok && time.Since(set.at) < silenceCacheTTL {
		return set.set
	}
	set := f.LoadSilences(ctx)
	f.silence.Store(silenceSnapshot{set: set, at: time.Now()})
	return set
}

// ActiveSilence 是给接口层用的静默快照，与求值用的 Silence 分开：
// 接口要下发匹配器原文给人看，求值只要编译后的 matcher。
type ActiveSilence struct {
	ID      string    `json:"id"`
	Comment string    `json:"comment"`
	EndsAt  time.Time `json:"endsAt"`
	// Permanent 让告警详情能显示「永久静默」而不是 9999 年那个哨兵日期。
	Permanent bool `json:"permanent"`
}

// ValidateMatchers 校验用户提交的匹配器，返回规范化后的表达式。
// 规范化很重要：同一条件不应因为空格或引号写法不同而存成两条。
func ValidateMatchers(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, errors.New("请至少填写一个匹配条件")
	}
	if len(in) > 32 {
		return nil, errors.New("单条静默最多 32 个匹配条件")
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if len(raw) > 1024 {
			return nil, errors.New("匹配条件过长")
		}
		ms, err := parseMatchers(raw)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			// 用编译后的键和值重新拼装，保证落库内容与匹配时的语义完全一致。
			key := m.key
			if strings.ContainsAny(key, " ,{}=\"") {
				key = fmt.Sprintf("%q", key)
			}
			val := m.value
			if m.re != nil && (strings.ContainsAny(val, ",{}=\"") || val == "") {
				val = fmt.Sprintf("%q", val)
			}
			expr := key + m.op + val
			if seen[expr] {
				continue
			}
			seen[expr] = true
			out = append(out, expr)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("请至少填写一个匹配条件")
	}
	if len(out) > 32 {
		return nil, errors.New("单条静默最多 32 个匹配条件")
	}
	return out, nil
}
