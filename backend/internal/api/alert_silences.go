package api

import (
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/alerts"
	"opshub/internal/store"
)

const (
	silenceMaxMinutes = 60 * 24 * 90 // 单条静默最长 90 天，再长应该去改规则
	silenceMinMinutes = 1
)

func (s *Server) registerAlertSilences(g *gin.RouterGroup) {
	// 静默列表所有人都能看：值班同学排查「为什么没收到通知」时需要这个信息，
	// 没有 alerts:view 连告警中心都进不去，所以权限跟着告警查看走。
	g.GET("/alert-silences", s.perm("alerts:view"), s.listSilences)
	// 但「静默掉一批告警」是典型的误操作放大器，只给管理权限。
	w := g.Group("/alert-silences", s.perm("alerts:manage"))
	w.POST("", s.createSilence)
	w.DELETE("/:id", s.deleteSilence)
}

func (s *Server) listSilences(c *gin.Context) {
	items, err := s.store.ListSilences(c.Request.Context())
	if err != nil {
		Fail(c, 500, "读取静默列表失败: "+err.Error())
		return
	}
	now := time.Now()
	active := 0
	for _, item := range items {
		if item.Active(now) {
			active++
		}
	}
	c.Header("Cache-Control", "no-store")
	OK(c, gin.H{"items": items, "active": active, "now": now})
}

type silenceReq struct {
	Matchers []string `json:"matchers"`
	// Permanent 为真时忽略 Minutes/EndsAt，结束时间用远期哨兵表示。
	Permanent bool    `json:"permanent"`
	Minutes   *int    `json:"minutes"`
	StartsAt  *string `json:"startsAt"`
	EndsAt    *string `json:"endsAt"`
	Comment   string  `json:"comment"`
}

// parseSilenceWindow 把「持续多少分钟」「显式起止时间」「永久」三种写法统一成区间。
// 只让填时长是主线用法（一键静默 2 小时），显式时间是给计划内变更提前排的。
func parseSilenceWindow(req *silenceReq) (time.Time, time.Time, error) {
	start := time.Now()
	if req.StartsAt != nil && strings.TrimSpace(*req.StartsAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.StartsAt))
		if err != nil {
			return start, start, errors.New("开始时间需为 RFC3339 格式")
		}
		start = t
	}
	// 永久静默优先于其余两种写法：三者同时给出时以永久为准，
	// 免得不小心把永久静默当成有限时长建出来。
	if req.Permanent {
		return start, store.PermanentSilenceEnd, nil
	}
	if req.EndsAt != nil && strings.TrimSpace(*req.EndsAt) != "" {
		end, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.EndsAt))
		if err != nil {
			return start, start, errors.New("结束时间需为 RFC3339 格式")
		}
		if !end.After(start) {
			return start, start, store.ErrSilenceExpired
		}
		if end.Sub(start) > silenceMaxMinutes*time.Minute {
			return start, start, errors.New("静默时长不能超过 90 天")
		}
		return start, end, nil
	}
	if req.Minutes == nil {
		return start, start, errors.New("请填写静默时长")
	}
	if *req.Minutes < silenceMinMinutes || *req.Minutes > silenceMaxMinutes {
		return start, start, errors.New("静默时长需在 1 分钟至 90 天之间")
	}
	return start, start.Add(time.Duration(*req.Minutes) * time.Minute), nil
}

func (s *Server) createSilence(c *gin.Context) {
	var req silenceReq
	if !bindRuleJSON(c, &req) {
		return
	}
	req.Comment = strings.TrimSpace(req.Comment)
	if req.Comment == "" {
		// 注释必填：半年后回看「这条告警为什么没人管」，只有它能解释原因。
		Fail(c, 400, "请填写静默原因，便于日后追溯")
		return
	}
	if len(req.Comment) > 512 {
		Fail(c, 400, "静默原因不能超过 512 字")
		return
	}
	matchers, err := alerts.ValidateMatchers(req.Matchers)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	start, end, err := parseSilenceWindow(&req)
	if err != nil {
		Fail(c, 400, err.Error())
		return
	}
	p := principalOf(c)
	item, err := s.store.CreateSilence(c.Request.Context(), &store.Silence{
		Matchers: matchers, StartsAt: start, EndsAt: end, Comment: req.Comment,
		CreatedBy: p.Username, CreatedByID: p.UserID,
	})
	if err != nil {
		Fail(c, 500, "创建静默失败: "+err.Error())
		return
	}
	c.Set("audit_target_name", req.Comment)
	c.Set("audit_detail", map[string]any{"matchers": matchers, "permanent": item.Permanent, "minutes": int(end.Sub(start).Minutes()), "silenceId": item.ID})
	OK(c, item)
}

func (s *Server) deleteSilence(c *gin.Context) {
	if err := s.store.DeleteSilence(c.Request.Context(), c.Param("id")); err != nil {
		failErr(c, err)
		return
	}
	c.Set("audit_detail", map[string]any{"silenceId": c.Param("id")})
	OK(c, gin.H{"ok": true})
}

// silenceCandidates 给出「静默这条告警」时可预填的匹配条件。
// 具体取值逻辑放在 store 包，避免 api 与 alerts 各写一套标签取值规则而互相不一致。
func silenceCandidates(a *store.Alert) []string { return store.SilenceCandidates(a) }
