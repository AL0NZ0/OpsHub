package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"opshub/internal/ansible"
	"opshub/internal/config"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

func TestImportHostsLimits(t *testing.T) {
	batch := "[" + strings.Repeat("{},", 999) + "{}]"
	if hosts, err := decodeHostImport(strings.NewReader(batch)); err != nil || len(hosts) != 1000 {
		t.Fatalf("batch size=%d err=%v", len(hosts), err)
	}
	for _, input := range []string{"[]", "null", "{}", "[{}", "[{}] []", "[{}] invalid", "[{}," + batch[1:]} {
		if _, err := decodeHostImport(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted malformed batch of length %d", len(input))
		}
	}
}

func TestImportHostsValidation(t *testing.T) {
	// 使用同一中间件验证仅导入接口放宽限制。冲突发生在 COPY 之前。
	router := gin.New()
	var audit map[string]any
	protected := router.Group("/api/v1", func(c *gin.Context) {
		c.Set("principal", &Principal{Perms: map[string]bool{"ansible:manage": true}})
		c.Next()
		audit = c.GetStringMap("audit_detail")
	})
	new(Server).registerAnsible(protected)
	post := func(path, body string, code int, fragment string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/ansible/hosts"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), fragment) {
			t.Fatalf("%s status=%d %s", path, w.Code, w.Body.String())
		}
	}
	const host = `{"name":"web1","address":"host.example","port":22,"group":"web","username":"ops"}`
	const sameEndpoint = `{"name":"web2","address":"HOST.EXAMPLE","port":22,"group":"app","username":"root"}`
	post("/import", strings.Repeat(" ", 1<<20)+"["+host+","+sameEndpoint+"]", 409, "第 2 条与第 1 条的地址和端口组合重复")
	if audit["requested"] != 2 || audit["imported"] != int64(0) {
		t.Fatalf("unexpected audit data: %v", audit)
	}
	post("/import", "["+host+","+host+"]", 409, "第 2 条与第 1 条的别名重复")
	post("/import", strings.Repeat(" ", 12<<20)+"[]", 413, "12 MiB")
	post("", strings.Repeat(" ", 1<<20)+host, 400, "request body too large")
}

func TestStartJobRequiresExplicitMode(t *testing.T) {
	s := &Server{Automation: &ansible.Manager{Runner: ansible.Runner{Binary: "fixture"}}}
	for _, body := range []string{`{}`, `{"check":null}`, `{"check":true}`, `{"check":false}`} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/ansible/jobs", strings.NewReader(body))
		s.startJob(c)
		modeMissing := body == "{}" || strings.Contains(body, "null")
		if w.Code != 400 || strings.Contains(w.Body.String(), "执行模式") != modeMissing {
			t.Errorf("unexpected validation for %s: %d %s", body, w.Code, w.Body)
		}
	}
}

func TestPostgresAnsible(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("use tests/postgres.sh with disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, _ := crypto.NewBox(make([]byte, 32))
	s := NewServer(&config.Config{StaticDir: t.TempDir(), JWTSecret: []byte("test"), AnsiblePlaybook: os.Getenv("OPSHUB_TEST_ANSIBLE"), AnsibleKnownHosts: t.TempDir() + "/missing"}, db, box, nil)
	if err = s.Automation.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Automation.Close()
	demo, err := db.GetUserByUsername(ctx, "demo")
	if err != nil {
		if _, err = db.CreateUser(ctx, "demo", "x"); err != nil {
			t.Fatal(err)
		}
		demo, err = db.GetUserByUsername(ctx, "demo")
		if err != nil {
			t.Fatal(err)
		}
	}
	token, _, err := s.signToken(demo)
	if err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	const password = "test-write-only"
	var lastMessage string
	call := func(method, path string, input any, status int) json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(input)
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if status != 401 {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if strings.Contains(w.Body.String(), password) {
			t.Fatal("secret returned")
		}
		if w.Code != status {
			t.Fatalf("%s %s: %d: %s", method, path, w.Code, w.Body.String())
		}
		var response struct {
			Data    json.RawMessage
			Message string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		lastMessage = response.Message
		return response.Data
	}
	decode := func(data []byte) obj {
		var result obj
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	call("GET", "/credentials", nil, 401)
	cred := decode(call("POST", "/credentials", obj{"kind": "password", "name": "demo", "secret": password}, 200))
	cp := "/credentials/" + cred["id"].(string)
	cred = decode(call("PUT", cp, cred, 200))
	call("GET", "/credentials", nil, 200)
	enc, err := db.CredentialCiphertext(ctx, store.Credential{ID: cred["id"].(string), Version: 2})
	if err != nil || bytes.Contains(enc, []byte(password)) {
		t.Fatal("expected encrypted password", err)
	}
	plain, err := box.Decrypt(enc)
	if err != nil || string(plain) != password {
		t.Fatal("edit lost credential")
	}
	h := decode(call("POST", "/ansible/hosts", obj{"name": "demo_node", "username": "ops", "address": "127.0.0.1", "port": 22, "group": "demo", "enabled": true}, 200))
	hp := "/ansible/hosts/" + h["id"].(string)
	call("POST", "/ansible/hosts", h, 409)
	batch := []obj{{"name": "import_01", "group": "demo", "username": "ops", "address": "192.0.2.1", "port": 22, "enabled": true}}
	call("POST", "/ansible/hosts/import", append(batch, h), 409)
	if !strings.Contains(lastMessage, "第 2 条的别名已存在") {
		t.Fatal(lastMessage)
	}
	call("POST", "/ansible/hosts/import", append(batch, obj{"name": "import_02", "username": "ops", "group": "demo", "address": h["address"], "port": 22}), 409)
	if !strings.Contains(lastMessage, "第 2 条的地址和端口组合已存在") {
		t.Fatal(lastMessage)
	}
	call("POST", "/ansible/hosts/import", batch, 200)
	call("GET", "/ansible/hosts", nil, 200)
	p := decode(call("POST", "/ansible/playbooks", obj{"name": "example", "content": "- hosts: all\n  gather_facts: false\n  tasks:\n    - debug:\n        msg: controller-only\n"}, 200))
	pp := "/ansible/playbooks/" + p["id"].(string)
	call("GET", pp, nil, 200)
	if strings.Contains(string(call("GET", "/ansible/playbooks", nil, 200)), "controller-only") {
		t.Fatal("list contained YAML")
	}
	if os.Getenv("OPSHUB_TEST_ANSIBLE") != "" {
		call("POST", "/ansible/syntax", p, 200)
		job := obj{"hosts": []obj{h}, "playbook": p, "credential": cred, "check": true, "forks": 3, "timeout": 30}
		h2 := decode(call("PUT", hp, h, 200))
		call("POST", "/ansible/jobs", job, 409)
		job["hosts"] = []obj{h2}
		run := func() string {
			return fmt.Sprintf("/ansible/jobs/%.0f", decode(call("POST", "/ansible/jobs", job, 200))["id"])
		}
		wait := func(path, state string) {
			t.Helper()
			for range 100 {
				time.Sleep(150 * time.Millisecond)
				item := decode(call("GET", path, nil, 200))
				if item["state"] == state {
					return
				}
				if item["state"] != "running" && item["state"] != "queued" {
					t.Fatalf("unexpected result %+v", item)
				}
			}
			t.Fatalf("waiting for %s", state)
		}
		path := run()
		wait(path, "success")
		call("POST", path+"/cancel", nil, 409)
		path = run()
		call("POST", path+"/cancel", nil, 200)
		wait(path, "cancelled")
		list := decode(call("GET", "/ansible/jobs?search=example&state=success", nil, 200))
		if list["total"] != float64(1) || len(list["items"].([]any)) != 1 {
			t.Fatalf("list: %v", list)
		}
		h = h2
	}
	for path, v := range map[string]obj{hp: h, pp: p, cp: cred} {
		call("DELETE", fmt.Sprintf("%s?version=%.0f", path, v["version"]), nil, 200)
	}
}

func TestPostgresAnsibleUI(t *testing.T) {
	if os.Getenv("OPSHUB_TEST_UI") != "1" || os.Getenv("OPSHUB_TEST_DB_URL") == "" {
		t.Skip("optional UI end-to-end test")
	}
	binary := os.Getenv("OPSHUB_TEST_ANSIBLE")
	if binary == "" {
		t.Fatal("set OPSHUB_TEST_ANSIBLE or install backend/.venv")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, os.Getenv("OPSHUB_TEST_DB_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	password := rand.Text()
	hash, err := crypto.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateUser(ctx, "ui-test", hash); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.Abs("../../../frontend")
	if err != nil {
		t.Fatal(err)
	}
	box, _ := crypto.NewBox(make([]byte, 32))
	s := NewServer(&config.Config{StaticDir: filepath.Join(dir, "dist"), JWTSecret: []byte(rand.Text()), AnsiblePlaybook: binary, AnsibleKnownHosts: t.TempDir() + "/missing"}, db, box, nil)
	if err = s.Automation.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Automation.Close()
	verifyPin, _, _ := sshFixture(t, s)
	defer verifyPin()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	cmd := exec.CommandContext(ctx, "node", "tests/ansible-live.mjs")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "OPSHUB_TEST_ORIGIN="+srv.URL, "OPSHUB_TEST_PASSWORD="+password)
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
}
