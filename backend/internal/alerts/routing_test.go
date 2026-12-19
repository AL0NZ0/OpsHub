package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	"opshub/internal/crypto"
	"opshub/internal/store"
)

const routesExample = `route:
  receiver: quiet
  group_by: [alertname]
  group_wait: 0s
  group_interval: 10s
  repeat_interval: 1h
  routes:
  - receiver: oncall
    match_re: {severity: 'critical|error'}
    continue: true
  - receiver: alice
    matchers: ['{cluster!="lab", service!~"api|web"}']
    routes:
    - matchers: ['env="prod"']
      group_by: []
  - receiver: bob
    match: {team: ops}
receivers:
- name: quiet
- name: alice
  user_id: a
  webhook_configs:
  - url: https://example.test/hook
    send_resolved: false
- name: bob
  user_id: b
  send_resolved: false
- name: oncall
  members: [alice,bob]
`

func TestRouting(t *testing.T) {
	cfg, err := ParseRouting(routesExample)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"cluster": "east", "severity": "critical", "env": "prod", "team": "ops"}
	res := cfg.Preview(labels, "firing")
	if !reflect.DeepEqual(res.Recipients, []string{"alice", "bob"}) || len(res.Matches) != 2 || len(res.Matches[1].GroupBy) != 0 || res.Matches[1].Receiver != "alice" || res.Matches[1].Wait != "0s" {
		t.Fatalf("unexpected matches %+v", res)
	}
	if _, mutated := labels["status"]; mutated {
		t.Fatal("preview mutated input")
	}
	resolved := cfg.Preview(labels, "resolved")
	if !reflect.DeepEqual(resolved.Recipients, []string{"alice"}) {
		t.Fatalf("resolved %+v", resolved)
	}
	if got := cfg.Preview(map[string]string{"severity": "notcritical", "cluster": "lab"}, "firing"); len(got.Recipients) != 0 {
		t.Fatal("regex must be anchored")
	}
	if got := cfg.Preview(map[string]string{"team": "ops", "service": "web"}, "firing"); len(got.Recipients) != 1 || got.Recipients[0] != "bob" {
		t.Fatal(got)
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseRouting(string(raw))
	if err != nil || !reflect.DeepEqual(again.Preview(labels, "firing"), res) {
		t.Fatalf("YAML round-trip %v", err)
	}
	for _, bad := range []string{
		strings.Replace(routesExample, "receiver: quiet", "receiver: lost", 1),
		strings.Replace(routesExample, "[alice,bob]", "[alice,oncall]", 1),
		strings.Replace(routesExample, "[alice,bob]", "[alice,alice]", 1),
		strings.Replace(routesExample, "group_by: []", "group_by: ['...',cluster]", 1),
		strings.Replace(routesExample, "group_interval: 10s", "group_interval: 0s", 1),
		strings.Replace(routesExample, "critical|error", "[", 1),
		strings.Replace(routesExample, "https://example.test", "file:///tmp", 1),
		strings.Replace(routesExample, "receiver: quiet", "receiver: quiet\n  matchers: ['x=y']", 1),
		routesExample + "\n---\nroute: {}\n",
		routesExample + "\ntemplates: ['secret_content']\n",
	} {
		if _, err = ParseRouting(bad); err == nil || strings.Contains(err.Error(), "secret_content") {
			t.Fatalf("invalid YAML or leaking error: %v", err)
		}
	}
}

func TestRoutingMatcherAndAlertmanagerRecovery(t *testing.T) {
	for _, m := range []string{`path="a,b"`, `"path"=~"a,.+"`, `{path!="xyz",path!~"b"}`} {
		parts, err := parseMatchers(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if !p.matches(map[string]string{"path": "a,b"}) {
				t.Fatal(m)
			}
		}
	}
	list, err := Parse("alertmanager", []byte(`{"status":"resolved","alerts":[{"labels":{"alertname":"API"}}]}`))
	if err != nil || list[0].Status != "resolved" || list[0].EndsAt == nil {
		t.Fatalf("root resolved status lost %v", err)
	}
}

// TestPostgresAlertRouting only runs in a fresh disposable PostgreSQL database.
func TestPostgresAlertRouting(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to a disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sql := func(q string, args ...any) { t.Helper(); _, err := db.Pool.Exec(ctx, q, args...); check(err) }
	var attempts atomic.Int32
	received := make(chan envelope, 8)
	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg envelope
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || r.Header.Get("X-OpsHub-Delivery") == "" {
			t.Error("invalid webhook")
		}
		if attempts.Add(1) == 1 {
			http.Error(w, "do-not-log", 503)
			return
		}
		received <- msg
		w.WriteHeader(204)
	}))
	defer wh.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	check(err)
	f := NewForwarder(db, box)
	before, err := f.LoadPolicy(ctx)
	check(err)
	if before.Version != 0 || before.Enabled {
		t.Fatal("requires an empty database with routing disabled")
	}
	a, err := db.CreateUser(ctx, "alice", "unused")
	check(err)
	b, err := db.CreateUser(ctx, "bob", "unused")
	check(err)
	cfg, err := ParseRouting(routesExample)
	check(err)
	cfg.Receivers[1].UserID = a.ID
	cfg.Receivers[2].UserID = b.ID
	hook := wh.URL + "/notify?token=dummy"
	cfg.Receivers[1].Hooks[0].URL = hook
	p, err := f.SavePolicy(ctx, &Policy{Config: *cfg, Enabled: true})
	check(err)
	if _, err = f.SavePolicy(ctx, before); !errors.Is(err, ErrPolicyChanged) {
		t.Fatal("stale editor accepted", err)
	}
	if _, err = f.TestReceiver(ctx, "alice", 0); !errors.Is(err, ErrPolicyChanged) {
		t.Fatal("stale test accepted")
	}
	public := p.Public()
	raw, _ := json.Marshal(public)
	if bytes.Contains(raw, []byte("dummy")) || !bytes.Contains(raw, []byte("secret://")) {
		t.Fatal("unmasked policy")
	}
	check(p.Resolve(&public.Config))
	if public.Config.Receivers[1].Hooks[0].URL != hook {
		t.Fatal("failed to preserve webhook")
	}
	var encrypted []byte
	check(db.Pool.QueryRow(ctx, "SELECT config_enc FROM alert_routing").Scan(&encrypted))
	if bytes.Contains(encrypted, []byte("dummy")) {
		t.Fatal("plaintext webhook")
	}
	send := func(fp, status string) *store.Alert {
		t.Helper()
		alert := &store.Alert{Title: "DiskFull", Source: "generic", Status: status, Severity: "critical", Labels: map[string]any{"instance": fp}, Fingerprint: fp, StartsAt: time.Now()}
		if status == "resolved" {
			now := time.Now()
			alert.EndsAt = &now
		}
		result, e := f.Accept(ctx, alert)
		check(e)
		return result
	}
	flush := func() {
		t.Helper()
		for n := 0; n < 10; n++ {
			more, e := f.flushBatch(ctx)
			check(e)
			if !more {
				return
			}
		}
		t.Fatal("group loop never idled")
	}
	unread := func(user string, want int) {
		t.Helper()
		n, err := db.UnreadAlerts(ctx, user)
		check(err)
		if n != want {
			t.Fatalf("unread %d want %d", n, want)
		}
	}
	deliver := func(want bool) {
		t.Helper()
		ok, err := f.deliver(ctx)
		check(err)
		if ok != want {
			t.Fatalf("deliver=%v want %v", ok, want)
		}
	}
	send("flap", "firing")
	send("flap", "resolved")
	flush()
	unread(a.ID, 0)
	unread(b.ID, 0)
	deliver(false)
	first := send("one", "firing")
	send("one", "firing")
	send("two", "firing")
	f = NewForwarder(db, box) // restart before dispatch
	flush()
	unread(a.ID, 1)
	unread(b.ID, 1)
	deliver(true)
	p, err = f.SavePolicy(ctx, &public)
	check(err) // unchanged channel retains retry
	sql("UPDATE alert_deliveries SET due=now()")
	deliver(true)
	select {
	case msg := <-received:
		if msg.Version != "4" || len(msg.Alerts) != 2 || msg.Status != "firing" || msg.Receiver != "oncall" || msg.GroupLabels["alertname"] != "DiskFull" || msg.CommonLabels["instance"] != "" {
			t.Fatalf("bad grouped body %+v", msg)
		}
	default:
		t.Fatal("webhook not received")
	}
	send("one", "firing")
	flush()
	unread(a.ID, 1)
	sql("UPDATE alert_batches SET due=now()")
	flush()
	unread(a.ID, 2)
	unread(b.ID, 2)
	deliver(true)
	send("one", "resolved")
	send("two", "resolved")
	flush()
	unread(a.ID, 2)
	sql("UPDATE alert_batches SET due=now()")
	flush()
	unread(a.ID, 3)
	unread(b.ID, 2)
	deliver(false)
	send("one", "resolved")
	flush()
	unread(a.ID, 3)
	next := send("one", "firing")
	if !next.StartsAt.After(first.StartsAt) {
		t.Fatal("new firing kept stale start")
	}
	flush()
	unread(a.ID, 4)
	unread(b.ID, 3)
	tests, err := f.TestReceiver(ctx, "alice", p.Version)
	check(err)
	if !reflect.DeepEqual(tests, []string{"alice"}) {
		t.Fatal(tests)
	}
	unread(a.ID, 5)
	unread(b.ID, 3)
	inbox, err := db.ListInbox(ctx, a.ID, 0, true)
	check(err)
	check(db.ReadInbox(ctx, b.ID, inbox[0].ID, false))
	unread(a.ID, 5)
	check(db.ReadInbox(ctx, a.ID, inbox[0].ID, true))
	unread(a.ID, 0)
	p.Config.Receivers[1].Hooks = nil
	p, err = f.SavePolicy(ctx, p)
	check(err)
	deliver(false)
	logs, err := db.ListForwardLogs(ctx, 50)
	check(err)
	logBody, _ := json.Marshal(logs)
	if len(logs) < 10 || bytes.Contains(logBody, []byte("do-not-log")) || bytes.Contains(logBody, []byte("dummy")) {
		t.Fatal("delivery history missing")
	}
	p.Enabled = false
	_, err = f.SavePolicy(ctx, p)
	check(err)
	var batches int
	check(db.Pool.QueryRow(ctx, "SELECT count(*) FROM alert_batches").Scan(&batches))
	if batches != 0 {
		t.Fatal("disabled batches remain")
	}
}
