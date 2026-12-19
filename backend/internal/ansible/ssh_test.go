package ansible

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"opshub/internal/store"
)

// 回环测试端只验证 SSH 握手并返回固定模块结果，不运行收到的命令。
func TestSSHLogin(t *testing.T) {
	binary := os.Getenv("OPSHUB_TEST_ANSIBLE")
	if binary == "" {
		t.Skip("set OPSHUB_TEST_ANSIBLE to test loopback SSH")
	}
	key := testKey(t)
	loginKey, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	_, serverPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := ssh.NewSignerFromKey(serverPrivate)
	if err != nil {
		t.Fatal(err)
	}
	password := make([]byte, 18)
	rand.Read(password)
	password = []byte(hex.EncodeToString(password))
	for _, kind := range []string{"key", "password"} {
		t.Run(kind, func(t *testing.T) {
			secret := key
			config := &ssh.ServerConfig{}
			if kind == "password" {
				secret = password
				config.PasswordCallback = func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
					if c.User() == "demo" && bytes.Equal(p, password) {
						return nil, nil
					}
					return nil, fmt.Errorf("expected test login")
				}
			} else {
				config.PublicKeyCallback = func(c ssh.ConnMetadata, p ssh.PublicKey) (*ssh.Permissions, error) {
					if c.User() == "demo" && bytes.Equal(p.Marshal(), loginKey.PublicKey().Marshal()) {
						return nil, nil
					}
					return nil, fmt.Errorf("expected test key")
				}
			}
			config.AddHostKey(serverKey)
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			go func() {
				for {
					conn, err := l.Accept()
					if err != nil {
						return
					}
					go respond(conn, config)
				}
			}()
			path := filepath.Join(t.TempDir(), "known_hosts")
			line := knownhosts.Line([]string{l.Addr().String()}, serverKey.PublicKey())
			if err = os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			spec := store.JobSpec{Playbook: store.Playbook{Content: `- hosts: all
  gather_facts: false
  vars:
    ansible_ssh_pipelining: true
    ansible_python_interpreter: /usr/bin/python3
  tasks:
    - name: Test connection
      ansible.builtin.ping:
`}, Forks: 1, Credential: store.Credential{Kind: kind},
				Hosts: []store.Host{{Username: "demo", Name: "demo_node", Group: "demo", Address: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port}}}
			if kind == "password" {
				spec.Hosts[0].HostKey = string(ssh.MarshalAuthorizedKey(serverKey.PublicKey()))
				if err := ValidateHost(&spec.Hosts[0]); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(t.TempDir(), "absent")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			report := NewRunner(binary, path).Run(ctx, spec, secret, nil, nil)
			if report.Message != "" || report.Hosts["demo_node"].OK != 1 {
				t.Fatalf("%+v", report)
			}
		})
	}
}

func respond(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	server, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(requests)
	for offer := range channels {
		ch, reqs, err := offer.Accept()
		if err != nil {
			return
		}
		for req := range reqs {
			req.Reply(req.Type == "exec", nil)
			if req.Type != "exec" {
				continue
			}
			io.Copy(io.Discard, ch)
			io.WriteString(ch, "{\"ping\":\"pong\",\"changed\":false}\n")
			ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
			ch.Close()
			break
		}
	}
}
