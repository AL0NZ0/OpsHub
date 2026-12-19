package api

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"opshub/internal/crypto"
	"opshub/internal/store"
)

const cookieName = "opshub_token"

type claims struct {
	UID      string `json:"uid"`
	Username string `json:"username"`
	jwt.RegisteredClaims
}

func (s *Server) signToken(u *store.User) (string, time.Time, error) {
	exp := time.Now().Add(12 * time.Hour)
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		UID: u.ID, Username: u.Username,
		RegisteredClaims: jwt.RegisteredClaims{Subject: u.ID, ExpiresAt: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(time.Now())},
	})
	tok, err := t.SignedString(s.cfg.JWTSecret)
	return tok, exp, err
}

// 登录失败限速：按 IP+用户名 简单计数，60s 窗口内 10 次失败后冷却。
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func (l *loginLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string][]time.Time{}
	}
	cutoff := time.Now().Add(-60 * time.Second)
	kept := l.attempts[key][:0]
	for _, t := range l.attempts[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	l.attempts[key] = kept
	return len(kept) < 10
}

func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string][]time.Time{}
	}
	l.attempts[key] = append(l.attempts[key], time.Now())
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

var limiter = &loginLimiter{}

type loginReq struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (s *Server) login(c *gin.Context) {
	var req loginReq
	if !bindJSON(c, &req) {
		return
	}
	key := c.ClientIP() + "|" + req.Username
	if !limiter.allow(key) {
		Fail(c, http.StatusTooManyRequests, "登录失败次数过多，请 1 分钟后再试")
		return
	}
	u, err := s.store.GetUserByUsername(c.Request.Context(), req.Username)
	if err != nil || u.Disabled || !crypto.CheckPassword(u.PasswordHash, req.Password) {
		limiter.fail(key)
		c.Set("audit_actor", req.Username)
		c.Set("audit_detail", map[string]any{"reason": "invalid credentials"})
		Fail(c, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	limiter.reset(key)
	tok, exp, err := s.signToken(u)
	if err != nil {
		Fail(c, 500, "签发令牌失败")
		return
	}
	_ = s.store.UpdateLastLogin(c.Request.Context(), u.ID)
	c.Set("audit_actor_id", u.ID)
	c.Set("audit_actor", u.Username)
	c.Set("audit_actor_role", u.RoleName)
	c.Set("audit_detail", map[string]any{"role": u.RoleName})
	// Cookie 用于页面刷新保活与 WebSocket 鉴权；前端同时保存 token 用于 Axios 头
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(cookieName, tok, int(time.Until(exp).Seconds()), "/", "", s.cfg.CookieSecure, true)
	OK(c, gin.H{"token": tok, "expiresAt": exp.UTC().Format(time.RFC3339), "user": gin.H{"id": u.ID, "username": u.Username, "roleName": u.RoleName}})
}

func (s *Server) logout(c *gin.Context) {
	c.SetCookie(cookieName, "", -1, "/", "", s.cfg.CookieSecure, true)
	OK(c, gin.H{"ok": true})
}

func (s *Server) me(c *gin.Context) {
	p := principalOf(c)
	u, err := s.store.GetUser(c.Request.Context(), p.UserID)
	if err != nil {
		Fail(c, 404, "用户不存在")
		return
	}
	ids := p.ClusterIDList
	if ids == nil {
		ids = []string{}
	}
	OK(c, gin.H{
		"id": u.ID, "username": u.Username, "createdAt": u.CreatedAt, "disabled": u.Disabled,
		"lastLoginAt": u.LastLoginAt, "roleId": u.RoleID, "roleName": u.RoleName, "roleBuiltin": p.Builtin,
		"permissions": p.Effective(), "clusterScope": p.ClusterScope, "clusterIds": ids,
	})
}

type passwordReq struct {
	OldPassword string `json:"oldPassword" binding:"required"`
	NewPassword string `json:"newPassword" binding:"required"`
}

func (s *Server) changePassword(c *gin.Context) {
	var req passwordReq
	if !bindJSON(c, &req) {
		return
	}
	if len(req.NewPassword) < 8 {
		Fail(c, 400, "新密码至少 8 位")
		return
	}
	uid := c.GetString("uid")
	u, err := s.store.GetUser(c.Request.Context(), uid)
	if err != nil {
		Fail(c, 404, "用户不存在")
		return
	}
	if !crypto.CheckPassword(u.PasswordHash, req.OldPassword) {
		Fail(c, 400, "原密码不正确")
		return
	}
	hash, err := crypto.HashPassword(req.NewPassword)
	if err != nil {
		Fail(c, 500, "密码加密失败")
		return
	}
	if err := s.store.UpdatePassword(c.Request.Context(), uid, hash); err != nil {
		Fail(c, 500, "保存失败")
		return
	}
	OK(c, gin.H{"ok": true})
}

func (s *Server) authRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		tokStr := ""
		if h := c.GetHeader("Authorization"); strings.HasPrefix(h, "Bearer ") {
			tokStr = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		}
		if tokStr == "" {
			if ck, err := c.Cookie(cookieName); err == nil {
				tokStr = ck
			}
		}
		if tokStr == "" {
			Fail(c, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		cl := &claims{}
		tok, err := jwt.ParseWithClaims(tokStr, cl, func(t *jwt.Token) (any, error) {
			if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, errors.New("unexpected signing method")
			}
			return s.cfg.JWTSecret, nil
		})
		if err != nil || !tok.Valid || cl.UID == "" {
			Fail(c, http.StatusUnauthorized, "登录已过期，请重新登录")
			return
		}
		ua, err := s.store.GetUserAccess(c.Request.Context(), cl.UID)
		if err != nil || ua.Disabled {
			Fail(c, http.StatusUnauthorized, "账号不存在或已禁用，请重新登录")
			return
		}
		p := buildPrincipal(ua)
		c.Set("principal", p)
		if cl.ExpiresAt != nil {
			c.Set("expires", cl.ExpiresAt.Time)
		}
		c.Set("uid", ua.ID)
		c.Set("username", ua.Username)
		c.Next()
	}
}
