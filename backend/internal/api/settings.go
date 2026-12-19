package api

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/store"
)

const (
	defaultAlertRetentionDays = 30
	minAlertRetentionDays     = 1
	maxAlertRetentionDays     = 3650
	alertPruneInterval        = 6 * time.Hour
)

// 告警清理：删除超过保留天数的告警（按最后出现时间）及其转发日志，默认保留 30 天。
// 保留天数保存在 system_settings，可在「用户与权限 → 系统设置」修改；后台每 6 小时清理一次，
// 多副本部署通过 advisory lock 只让一个副本执行。

func normalizeAlertRetentionDays(days int) (int, bool) {
	if days < minAlertRetentionDays || days > maxAlertRetentionDays {
		return 0, false
	}
	return days, true
}

func (s *Server) defaultRetentionDays() int {
	if d := s.cfg.AlertRetentionDays; d >= minAlertRetentionDays && d <= maxAlertRetentionDays {
		return d
	}
	return defaultAlertRetentionDays
}

func (s *Server) ensureAlertRetentionSetting() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.store.EnsureSetting(ctx, store.SettingAlertRetentionDays, strconv.Itoa(s.defaultRetentionDays())); err != nil {
		log.Printf("初始化告警保留天数设置失败（将使用默认值 %d 天）: %v", s.defaultRetentionDays(), err)
	}
}

func (s *Server) alertRetentionDays(ctx context.Context) int {
	v, ok, err := s.store.GetSetting(ctx, store.SettingAlertRetentionDays)
	if err != nil {
		log.Printf("读取告警保留天数设置失败，使用默认值 %d 天: %v", s.defaultRetentionDays(), err)
		return s.defaultRetentionDays()
	}
	if !ok {
		return s.defaultRetentionDays()
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		log.Printf("告警保留天数设置值无效(%q)，使用默认值 %d 天", v, s.defaultRetentionDays())
		return s.defaultRetentionDays()
	}
	if d, valid := normalizeAlertRetentionDays(n); valid {
		return d
	}
	return s.defaultRetentionDays()
}

func (s *Server) getAlertRetention(c *gin.Context) {
	days := s.alertRetentionDays(c.Request.Context())
	OK(c, gin.H{"retentionDays": days, "defaultDays": defaultAlertRetentionDays, "minDays": minAlertRetentionDays, "maxDays": maxAlertRetentionDays})
}

type alertRetentionReq struct {
	RetentionDays *int `json:"retentionDays"`
}

func (s *Server) updateAlertRetention(c *gin.Context) {
	var req alertRetentionReq
	if !bindJSON(c, &req) {
		return
	}
	if req.RetentionDays == nil {
		Fail(c, 400, "请填写告警保留天数")
		return
	}
	days, ok := normalizeAlertRetentionDays(*req.RetentionDays)
	if !ok {
		Fail(c, 400, "告警保留天数需在 1–3650 天之间")
		return
	}
	ctx := c.Request.Context()
	if err := s.store.SetSetting(ctx, store.SettingAlertRetentionDays, strconv.Itoa(days)); err != nil {
		Fail(c, 500, "保存告警保留设置失败: "+err.Error())
		return
	}
	c.Set("audit_detail", gin.H{"retentionDays": days})
	log.Printf("告警保留天数已调整为 %d 天", days)
	OK(c, gin.H{"retentionDays": days, "defaultDays": defaultAlertRetentionDays, "minDays": minAlertRetentionDays, "maxDays": maxAlertRetentionDays})
}

// pruneExpiredAlertsOnce 获取选主锁后执行一次清理，返回删除数量。
func (s *Server) pruneExpiredAlertsOnce(ctx context.Context) (days int, alerts, forwardLogs int64, ran bool, err error) {
	release, ok, err := s.store.TryAdvisoryLock(ctx, store.LockAlertPruner)
	if err != nil {
		return 0, 0, 0, false, err
	}
	if !ok {
		return 0, 0, 0, false, nil
	}
	defer release()
	days = s.alertRetentionDays(ctx)
	alerts, forwardLogs, err = s.store.PruneAlerts(ctx, time.Now().AddDate(0, 0, -days))
	if err != nil {
		return days, 0, 0, true, err
	}
	return days, alerts, forwardLogs, true, nil
}

func (s *Server) pruneAlertsNow(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	days, alerts, logs, ran, err := s.pruneExpiredAlertsOnce(ctx)
	if err != nil {
		log.Printf("手动清理过期告警失败: %v", err)
		Fail(c, 500, "清理过期告警失败: "+err.Error())
		return
	}
	if !ran {
		Fail(c, 409, "已有告警清理任务正在执行，请稍后重试")
		return
	}
	c.Set("audit_detail", gin.H{"retentionDays": days, "deletedAlerts": alerts, "deletedForwardLogs": logs})
	if alerts > 0 || logs > 0 {
		log.Printf("手动清理过期告警完成：保留 %d 天，删除告警 %d 条、转发日志 %d 条", days, alerts, logs)
	}
	OK(c, gin.H{"retentionDays": days, "deletedAlerts": alerts, "deletedForwardLogs": logs})
}

func (s *Server) startAlertPruner() {
	go func() {
		run := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			days, alerts, logs, ran, err := s.pruneExpiredAlertsOnce(ctx)
			if err != nil {
				log.Printf("自动清理过期告警失败: %v", err)
				return
			}
			if ran && (alerts > 0 || logs > 0) {
				log.Printf("自动清理过期告警完成：保留 %d 天，删除告警 %d 条、转发日志 %d 条", days, alerts, logs)
			}
		}
		// 启动后先清理一次，避免升级后历史过期告警长期占用空间。
		run()
		ticker := time.NewTicker(alertPruneInterval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
}
