package ansible

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"opshub/internal/store"
)

const demo = `---
- name: Preview
  hosts: all
  gather_facts: false
  tasks:
    - name: Verify parameters
      ansible.builtin.assert:
        that: region == "demo"
    - name: Controller only
      ansible.builtin.debug:
        msg: "ready {{ inventory_hostname }}"
    - name: Confidential
      no_log: true
      ansible.builtin.debug:
        msg: "not displayed"
`

func testKey(t *testing.T) []byte {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("temporary"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := ValidateCredential(store.Credential{Name: "demo", Kind: "key"}, string(pem.EncodeToMemory(block)), "temporary")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ssh.ParsePrivateKey(result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestValidation(t *testing.T) {
	testKey(t)
	if err := ValidatePlaybook(store.Playbook{Name: "Demo", Content: demo}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "- name: missing", "- hosts: all\n  connection: local", "- hosts: [", demo + "---\n", "- hosts: all\n  vars:\n    ansible_password: example"} {
		if ValidatePlaybook(store.Playbook{Name: "demo", Content: s}) == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, addr := range []string{"", "-x", "one:22", "https://test", "host\nother", "{{test}}"} {
		if ValidateHost(&store.Host{Username: "demo", Name: "web", Group: "demo", Port: 22, Address: addr}) == nil {
			t.Errorf("accepted %q", addr)
		}
	}
	if ValidateOptions(store.JobSpec{Forks: 5, Timeout: 10, Vars: map[string]any{"ansible_host": "x"}}) == nil {
		t.Fatal("unexpected connection override")
	}
}

func TestNestedExtraVars(t *testing.T) {
	spec := store.JobSpec{Forks: 5, Timeout: 600, Vars: map[string]any{"config": []any{map[string]any{"password": "example"}}}}
	if ValidateOptions(spec) == nil {
		t.Fatal("unexpected nested sensitive variable")
	}
}

func TestEventStream(t *testing.T) {
	s := stream{secret: "private", report: store.Report{Hosts: map[string]store.Recap{}}}
	for range 503 {
		s.Write([]byte("discarded\nOPS"))
		s.Write([]byte("HUB {\"status\":\"changed\",\"host\":\"example\",\"message\":\"private\"}\n"))
	}
	if s.report.Dropped != 3 || s.report.Hosts["example"].Changed != 503 || strings.Contains(s.report.Events[0].Message, "private") {
		t.Fatal("event stream")
	}
}

// Only built-in controller-side tasks, no connection is opened.
func TestRealPlaybook(t *testing.T) {
	binary := os.Getenv("OPSHUB_TEST_ANSIBLE")
	if binary == "" {
		t.Skip("set OPSHUB_TEST_ANSIBLE to run the isolated CLI test")
	}
	runner := NewRunner(binary, t.TempDir()+"/absent")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	spec := store.JobSpec{Playbook: store.Playbook{Name: "demo", Content: demo}, Hosts: []store.Host{{Username: "demo", Name: "demo_node", Address: "127.0.0.1", Group: "demo", Port: 22}}, Forks: 1, Vars: map[string]any{"region": "demo"}}
	if err := runner.Syntax(ctx, spec.Playbook); err != nil {
		t.Fatal(err)
	}
	if err := runner.Syntax(ctx, store.Playbook{Content: "- hosts: all\n  unknown_play_setting: true"}); err == nil {
		t.Fatal("unexpected syntax success")
	}
	for _, kind := range []string{"password", "key"} {
		spec.Credential = store.Credential{Kind: kind}
		spec.Check = kind == "password"
		secret := []byte("temporary")
		if kind == "key" {
			secret = testKey(t)
		}
		r := runner.Run(ctx, spec, secret, nil, nil)
		if r.Message != "" || r.Hosts["demo_node"].OK != 3 {
			t.Fatalf("%s: %+v", kind, r)
		}
		found := false
		for _, e := range r.Events {
			if strings.Contains(e.Message, "not displayed") {
				t.Fatal("no_log ignored")
			}
			if e.Message == "ready demo_node" {
				found = true
			}
		}
		if !found {
			t.Fatalf("no debug record: %+v", r)
		}
	}
}

func TestControllerFailureAndDeadline(t *testing.T) {
	binary := os.Getenv("OPSHUB_TEST_ANSIBLE")
	if binary == "" {
		t.Skip("set OPSHUB_TEST_ANSIBLE for the CLI test")
	}
	runner := NewRunner(binary, t.TempDir()+"/absent")
	spec := store.JobSpec{
		Credential: store.Credential{Kind: "password"},
		Hosts:      []store.Host{{Username: "demo", Name: "demo_node", Address: "127.0.0.1", Group: "demo", Port: 22}}, Forks: 1,
	}
	for _, tc := range []struct {
		name, body string
		deadline   time.Duration
	}{
		{"failure", "    - ansible.builtin.fail:\n        msg: planned failure", 15 * time.Second},
		{"unmatched", "    - ansible.builtin.debug:\n        msg: unreachable", 15 * time.Second},
		{"timeout", "    - ansible.builtin.pause:\n        seconds: 30", 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), tc.deadline)
			defer cancel()
			group := "all"
			if tc.name == "unmatched" {
				group = "absent_group"
			}
			spec.Playbook.Content = "- hosts: " + group + "\n  gather_facts: false\n  tasks:\n" + tc.body + "\n"
			started := time.Now()
			report := runner.Run(ctx, spec, []byte("test-only"), nil, nil)
			if report.Message == "" {
				t.Fatal("unexpected success")
			}
			if tc.name == "timeout" && (ctx.Err() != context.DeadlineExceeded || time.Since(started) > 8*time.Second) {
				t.Fatal("did not stop at deadline")
			}
			if tc.name == "failure" && report.Hosts["demo_node"].Failed != 1 {
				t.Fatalf("missing failed task %+v", report)
			}
			if tc.name == "unmatched" && len(report.Hosts) > 0 {
				t.Fatal("unexpected host")
			}
		})
	}
}

func TestLoginOverrides(t *testing.T) {
	spec := store.JobSpec{Forks: 1, Timeout: 60, Vars: map[string]any{"ansible_user": "kylin", "ansible_become_user": "root", "ansible_become": true}}
	if err := ValidateOptions(spec); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]any{"ansible_user": "ops x", "ansible_become_user": 4, "ansible_become": "yes", "ansible_password": "x", "ansible_connection": "local"} {
		spec.Vars = map[string]any{key: value}
		if ValidateOptions(spec) == nil {
			t.Fatal(key)
		}
	}
	var d diagnostic
	d.Write([]byte("couldn't resolve module/action 'missing.demo.tool'\nOrigin: /tmp/private/playbook.yml:19:7"))
	if msg := d.reason(); !strings.Contains(msg, "missing.demo.tool") || !strings.Contains(msg, "19") || strings.Contains(msg, "private") {
		t.Fatal(msg)
	}
}
