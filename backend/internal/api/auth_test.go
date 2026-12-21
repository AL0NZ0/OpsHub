package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func TestPodExecOrigin(t *testing.T) {
	s := &Server{cfg: &config.Config{CORSOrigins: []string{"https://console.example:9443"}}}
	for _, tc := range []struct {
		host, origin string
		allow        bool
	}{
		{"console.example", "", true},
		{"console.example", "https://console.example", true},
		{"console.example:443", "https://CONSOLE.example", true},
		{"console.example", "http://console.example:80", true},
		{"console.example:18080", "http://console.example:18080", true},
		{"backend.example:18080", "https://console.example:9443", true},
		{"console.example", "https://console.example:8443", false},
		{"console.example", "https://console.example.invalid", false},
		{"console.example", "https://console.example@other.example", false},
		{"console.example", "https://other.example/://console.example", false},
		{"console.example", "file://console.example", false},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		if s.wsCheckOrigin(req) != tc.allow {
			t.Errorf("host=%q origin=%q want allow=%t", tc.host, tc.origin, tc.allow)
		}
	}
}

func TestLoginLimiter(t *testing.T) {
	var l loginLimiter
	key := sha256.Sum256([]byte("client|account"))
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 2 * loginLimit {
		wg.Go(func() {
			if l.allow(key) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != loginLimit {
		t.Fatalf("concurrent login attempts accepted: %d", accepted.Load())
	}
	w := l.attempts[key].Value.(*loginWindow)
	w.times[0] = time.Now().Add(-2 * time.Minute)
	if !l.allow(key) || l.allow(key) {
		t.Fatal("sliding window did not release exactly one attempt")
	}
	l.reset(key)
	if l.recent.Len() != 0 || !l.allow(key) {
		t.Fatal("successful login did not release the window")
	}
	l.attempts[key].Value.(*loginWindow).times[0] = time.Now().Add(-2 * time.Minute)
	for i := range maxLoginKeys + 1 {
		if !l.allow(sha256.Sum256([]byte(strconv.Itoa(i)))) {
			t.Fatal("new client locked out by a full limiter")
		}
	}
	if len(l.attempts) != maxLoginKeys || l.recent.Len() != maxLoginKeys || l.attempts[key] != nil {
		t.Fatal("limiter did not bound and evict old entries")
	}
}

func TestPostgresAuthSessions(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("use tests/postgres.sh with a disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const initial = "fixture-1"
	hash, err := crypto.HashPassword(initial)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := db.CreateUser(ctx, "session-admin", hash)
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(ctx, "session-user", hash)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{StaticDir: t.TempDir(), JWTSecret: []byte("local-test-only")}
	s := &Server{cfg: cfg, store: db, auditCh: make(chan *store.AuditLog, 100)}
	peer := &Server{cfg: cfg, store: db, auditCh: make(chan *store.AuditLog, 100)}
	router, other := s.buildRouter(), peer.buildRouter()

	type body = map[string]any
	request := func(method, path, bearer, cookie string, data body, want int) *httptest.ResponseRecorder {
		t.Helper()
		buf, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(buf))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		if method == "GET" {
			other.ServeHTTP(w, req)
		} else {
			router.ServeHTTP(w, req)
		}
		if w.Code != want {
			t.Fatalf("%s %s: status=%d want=%d", method, path, w.Code, want)
		}
		if strings.Contains(w.Body.String(), "session_version") || strings.Contains(w.Body.String(), hash) {
			t.Fatal("private account fields exposed")
		}
		return w
	}
	login := func(username, password string) string {
		t.Helper()
		w := request("POST", "/auth/login", "", "", body{"username": username, "password": password}, 200)
		var response struct{ Data struct{ Token string } }
		cookies := w.Result().Cookies()
		if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Data.Token == "" ||
			len(cookies) != 1 || cookies[0].Name != cookieName || !cookies[0].HttpOnly || cookies[0].Value != response.Data.Token {
			t.Fatal("login should issue one matching HttpOnly cookie and bearer")
		}
		return response.Data.Token
	}
	cleared := func(w *httptest.ResponseRecorder) {
		t.Helper()
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != cookieName || cookies[0].MaxAge >= 0 {
			t.Fatal("auth cookie not cleared")
		}
	}
	me := func(bearer, cookie string, want int) {
		t.Helper()
		request("GET", "/auth/me", bearer, cookie, nil, want)
	}
	request("POST", "/auth/login", "", "", body{"username": "mistyped-secret", "password": initial}, 401)
	select {
	case entry := <-s.auditCh:
		data, _ := json.Marshal(entry)
		if entry.ActorName != "anonymous" || entry.Result != "failed" || bytes.Contains(data, []byte("mistyped-secret")) ||
			bytes.Contains(data, []byte(initial)) {
			t.Fatal("failed login audit persisted unverified credentials")
		}
	default:
		t.Fatal("missing failed login audit")
	}
	// 升级前的令牌既无 jti 也无版本号，升级后仍能使用及单独注销。
	legacy := func(exp int64) string {
		t.Helper()
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"uid": user.ID, "sub": user.ID, "username": user.Username, "iat": time.Now().Unix(), "exp": exp,
		}).SignedString(cfg.JWTSecret)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	old := legacy(time.Now().Add(time.Hour).Unix())
	me("", old, 200)
	me(legacy(time.Now().Add(-time.Hour).Unix()), "", 401)
	a, b := login(user.Username, initial), login(user.Username, initial)
	if a == b {
		t.Fatal("independent sessions must have distinct ids")
	}
	watchExec := func(token, cluster string) context.Context {
		t.Helper()
		session, ok := peer.parseSession(token)
		if !ok {
			t.Fatal("cannot parse fixture session")
		}
		stream, stop := peer.podExecContext(ctx, session, cluster, 10*time.Millisecond)
		t.Cleanup(stop)
		return stream
	}
	expectClosed := func(stream context.Context) {
		t.Helper()
		select {
		case <-stream.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("exec continued after revocation")
		}
	}
	execA, execB := watchExec(a, "primary"), watchExec(b, "primary")
	if _, err := db.Pool.Exec(ctx, `INSERT INTO revoked_sessions VALUES ('expired', now() - interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	cleared(request("POST", "/auth/logout", "", old, nil, 200))
	me(old, "", 401)
	me(a, "", 200)
	cleared(request("POST", "/auth/logout", a, "", nil, 200))
	expectClosed(execA)
	if execB.Err() != nil {
		t.Fatal("logout closed a different exec session")
	}
	sessionA, _ := peer.parseSession(a)
	if peer.stillAllowed(ctx, &remoteTarget{}, sessionA) {
		t.Fatal("SSH accepted a revoked session")
	}
	me(a, b, 401)
	me("", a, 401)
	me("", b, 200)
	var revoked int
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM revoked_sessions`).Scan(&revoked); err != nil || revoked != 2 {
		t.Fatalf("revocations=%d want=2 after pruning, err=%v", revoked, err)
	}
	// 不同副本同时退出同一会话。若后到的一方已看到撤销，401 也符合预期。
	concurrent := login(user.Username, initial)
	codes := make(chan int, 2)
	for _, handler := range []http.Handler{router, other} {
		go func() {
			req := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
			req.AddCookie(&http.Cookie{Name: cookieName, Value: concurrent})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	left, right := <-codes, <-codes
	if !((left == 200 && right == 200) || (left == 200 && right == 401) || (left == 401 && right == 200)) {
		t.Fatalf("concurrent logout status codes: %d and %d", left, right)
	}
	me(concurrent, "", 401)
	me("", b, 200)
	otherSession := login(user.Username, initial)
	stale := legacy(time.Now().Add(2 * time.Hour).Unix())
	me(stale, "", 200)
	request("POST", "/auth/password", b, "", body{"oldPassword": "wrong", "newPassword": "fixture-2"}, 400)
	request("POST", "/auth/password", b, "", body{"oldPassword": initial, "newPassword": strings.Repeat("字", 25)}, 400)
	me(otherSession, "", 200)
	cleared(request("POST", "/auth/password", b, "", body{"oldPassword": initial, "newPassword": "fixture-2"}, 200))
	expectClosed(execB)
	me(b, "", 401)
	me(otherSession, "", 401)
	me(stale, "", 401)
	if err := db.UpdatePassword(ctx, user.ID, hash, user.SessionVersion); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale change overwrote newer password: %v", err)
	}
	cur := login(user.Username, "fixture-2")
	adminToken := login(admin.Username, initial)
	update := func(data body) {
		t.Helper()
		request("PATCH", "/users/"+user.ID, adminToken, "", data, 200)
	}
	update(body{"disabled": false})
	me(cur, "", 200)
	role, err := db.CreateRole(ctx, &store.Role{Name: "scoped-exec", Permissions: []string{"k8s:exec"},
		ClusterScope: "selected", ClusterIDs: []string{"primary"}})
	if err != nil {
		t.Fatal(err)
	}
	primary, secondary := watchExec(cur, "primary"), watchExec(cur, "secondary")
	update(body{"roleId": role.ID})
	expectClosed(secondary)
	if primary.Err() != nil {
		t.Fatal("exec disconnected despite sufficient permission")
	}
	role.Permissions = []string{"k8s:view"}
	if _, err := db.UpdateRole(ctx, role); err != nil {
		t.Fatal(err)
	}
	expectClosed(primary)
	update(body{"roleId": user.RoleID})
	me(cur, "", 200)
	update(body{"password": "fixture-3"})
	me(cur, "", 401)
	cur = login(user.Username, "fixture-3")
	update(body{"disabled": true})
	me(cur, "", 401)
	request("POST", "/auth/login", "", "", body{"username": user.Username, "password": "fixture-3"}, 401)
	update(body{"disabled": false})
	me(cur, "", 401)
	me(login(user.Username, "fixture-3"), "", 200)
	request("PATCH", "/users/"+admin.ID, adminToken, "", body{"disabled": true}, 400)
	cleared(request("PATCH", "/users/"+admin.ID, adminToken, "", body{"password": "fixture-4"}, 200))
	me(adminToken, "", 401)
	me(login(admin.Username, "fixture-4"), "", 200)

	// 使用独立测试库中的两个管理员并发删除和禁用，任意执行顺序都应保留一个。
	results := make(chan error, 2)
	go func() { results <- db.DeleteUser(ctx, admin.ID) }()
	go func() {
		disabled := true
		_, err := db.UpdateUser(ctx, user.ID, "", &disabled, nil)
		results <- err
	}()
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, store.ErrLastAdmin)) || (second == nil && errors.Is(first, store.ErrLastAdmin))) {
		t.Fatalf("admin guard expected one rollback, got %v and %v", first, second)
	}
}
