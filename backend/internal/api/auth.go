package api

import (
	"container/list"
	"crypto/rand"
	"crypto/sha256"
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
const terminalRecheckInterval = 25 * time.Second

type claims struct {
	UID      string `json:"uid"`
	Username string `json:"username"`
	Version  int64  `json:"ver"`
	jwt.RegisteredClaims
}

func (s *Server) signToken(u *store.User) (string, time.Time, error) {
	now := time.Now().Truncate(time.Second)
	exp := now.Add(12 * time.Hour)
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		UID: u.ID, Username: u.Username, Version: u.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{ID: rand.Text(), Subject: u.ID, ExpiresAt: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(now)},
	})
	tok, err := t.SignedString(s.cfg.JWTSecret)
	return tok, exp, err
}

const (
	loginLimit   = 10
	maxLoginKeys = 4096
)

type loginWindow struct {
	key   [32]byte
	times []time.Time
}

// 只保存 IP+用户名的摘要；按最后尝试时间回收，容量用满时淘汰最早的键。
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[[32]byte]*list.Element
	recent   list.List
}

func (l *loginLimiter) allow(key [32]byte) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = make(map[[32]byte]*list.Element)
	}
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	for l.recent.Len() > 0 {
		oldest := l.recent.Back().Value.(*loginWindow)
		if oldest.times[len(oldest.times)-1].After(cutoff) {
			break
		}
		l.remove(oldest.key)
	}
	elem := l.attempts[key]
	if elem == nil {
		if l.recent.Len() >= maxLoginKeys {
			l.remove(l.recent.Back().Value.(*loginWindow).key)
		}
		elem = l.recent.PushFront(&loginWindow{key: key})
		l.attempts[key] = elem
	}
	w := elem.Value.(*loginWindow)
	kept := w.times[:0]
	for _, t := range w.times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= loginLimit {
		return false
	}
	// 先占位，避免并发校验同时放行。登录成功后重置窗口。
	w.times = append(kept, now)
	l.recent.MoveToFront(elem)
	return true
}

func (l *loginLimiter) remove(key [32]byte) {
	if elem := l.attempts[key]; elem != nil {
		l.recent.Remove(elem)
		delete(l.attempts, key)
	}
}

func (l *loginLimiter) reset(key [32]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.remove(key)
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
	key := sha256.Sum256([]byte(c.ClientIP() + "|" + req.Username))
	if !limiter.allow(key) {
		c.Set("audit_detail", map[string]any{"reason": "rate limited"})
		Fail(c, http.StatusTooManyRequests, "登录失败次数过多，请 1 分钟后再试")
		return
	}
	ctx := c.Request.Context()
	u, err := s.store.GetUserByUsername(ctx, req.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		limiter.reset(key)
		Fail(c, 503, "登录服务暂不可用，请稍后重试")
		return
	}
	if err != nil || u.Disabled || !crypto.CheckPassword(u.PasswordHash, req.Password) {
		// 未通过校验的用户名可能是误填的密码，不能作为审计操作者。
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
	if err := s.store.UpdateLastLogin(ctx, u.ID, u.SessionVersion); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			Fail(c, 401, "账号状态已变化，请重新登录")
			return
		}
		Fail(c, 503, "登录服务暂不可用，请稍后重试")
		return
	}
	c.Set("audit_actor_id", u.ID)
	c.Set("audit_actor", u.Username)
	c.Set("audit_actor_role", u.RoleName)
	c.Set("audit_detail", map[string]any{"role": u.RoleName})
	// Cookie 用于页面刷新保活与 WebSocket 鉴权；前端同时保存 token 用于 Axios 头
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(cookieName, tok, int(time.Until(exp).Seconds()), "/", "", s.cfg.CookieSecure, true)
	OK(c, gin.H{"token": tok, "expiresAt": exp.UTC().Format(time.RFC3339), "user": gin.H{"id": u.ID, "username": u.Username, "roleName": u.RoleName}})
}

func (s *Server) clearAuthCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(cookieName, "", -1, "/", "", s.cfg.CookieSecure, true)
}

func (s *Server) logout(c *gin.Context) {
	s.clearAuthCookie(c)
	if err := s.store.RevokeSession(c.Request.Context(), c.MustGet("session").(store.Session)); err != nil {
		Fail(c, 503, "会话撤销失败，请稍后重试")
		return
	}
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
	if len(req.NewPassword) > 72 {
		Fail(c, 400, "密码不能超过 72 字节")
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
	session := c.MustGet("session").(store.Session)
	if err := s.store.UpdatePassword(c.Request.Context(), uid, hash, session.Version); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			Fail(c, 401, "账号状态已变化，请重新登录")
			return
		}
		Fail(c, 500, "保存失败")
		return
	}
	s.clearAuthCookie(c)
	OK(c, gin.H{"ok": true})
}

func (s *Server) parseSession(raw string) (store.Session, bool) {
	cl := &claims{}
	tok, err := jwt.ParseWithClaims(raw, cl, func(_ *jwt.Token) (any, error) {
		return s.cfg.JWTSecret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil || !tok.Valid || cl.UID == "" || cl.UID != cl.Subject {
		return store.Session{}, false
	}
	// 使用验签后的二进制签名，不依赖原始字符串的编码形式或旧令牌缺失的 jti。
	return store.Session{
		UserID: cl.UID, Version: cl.Version, ExpiresAt: cl.ExpiresAt.Time,
		Fingerprint: sha256.Sum256(tok.Signature),
	}, true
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
		session, ok := s.parseSession(tokStr)
		if !ok {
			Fail(c, http.StatusUnauthorized, "登录已过期，请重新登录")
			return
		}
		ua, err := s.store.GetSessionAccess(c.Request.Context(), session)
		if errors.Is(err, store.ErrNotFound) {
			Fail(c, http.StatusUnauthorized, "登录已失效，请重新登录")
			return
		}
		if err != nil {
			Fail(c, 503, "登录服务暂不可用，请稍后重试")
			return
		}
		p := buildPrincipal(ua)
		c.Set("principal", p)
		c.Set("session", session)
		c.Set("uid", ua.ID)
		c.Set("username", ua.Username)
		c.Next()
	}
}
