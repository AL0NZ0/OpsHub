package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"opshub/internal/crypto"
)

func TestParseLokiOptions(t *testing.T) {
	s := &Server{}
	req := dsReq{Name: "Loki", Type: "LOKI", URL: "http://loki.example.test/prefix/loki/api/v1/"}
	ds, _, err := s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Type != "loki" || ds.URL != "http://loki.example.test/prefix" || ds.AuthType != "none" {
		t.Fatalf("unexpected Loki defaults: %+v", ds)
	}

	req.URL = "http://loki.example.test:3100/"
	req.Extra = map[string]any{
		"timeoutSeconds": float64(15), "headers": map[string]any{"X-Scope-OrgID": "team-a"}, "unknown": "ignored", "indexPattern": "x-*",
	}
	ds, _, err = s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	headers, _ := ds.Extra["headers"].(map[string]string)
	if ds.URL != "http://loki.example.test:3100" || ds.Extra["timeoutSeconds"] != 15 || headers["X-Scope-OrgID"] != "team-a" ||
		ds.Extra["unknown"] != nil || ds.Extra["indexPattern"] != nil {
		t.Fatalf("Loki options lost or leaked: %+v", ds.Extra)
	}
}

func TestParseLokiRejectsUnsafeInput(t *testing.T) {
	s := &Server{}
	for _, rawURL := range []string{
		"https://user:private-value@loki.example.test",
		"https://loki.example.test?token=private-value",
		"https://loki.example.test#private-value",
	} {
		req := dsReq{Name: "Loki", Type: "loki", URL: rawURL}
		if _, _, err := s.parseDSReq(&req, nil); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Error("unsafe Loki URL was accepted or reflected in an error")
		}
	}
	req := dsReq{Name: "Loki", Type: "loki", URL: "https://loki.example.test", AuthType: "apikey", Secret: "x"}
	if _, _, err := s.parseDSReq(&req, nil); err == nil {
		t.Error("Loki accepted API key auth")
	}
	for _, header := range []string{"Authorization", "Cookie", "X-Auth-Token", "X-Secret"} {
		t.Run(header, func(t *testing.T) {
			req := dsReq{Name: "Loki", Type: "loki", URL: "https://loki.example.test",
				Extra: map[string]any{"headers": map[string]any{header: "private-value"}}}
			if _, _, err := s.parseDSReq(&req, nil); err == nil || strings.Contains(err.Error(), "private-value") {
				t.Error("sensitive header accepted or reflected")
			}
		})
	}
}

func TestLokiBearerAuthLifecycle(t *testing.T) {
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{box: box}
	req := dsReq{Name: "Loki", Type: "loki", AuthType: "bearer", URL: "https://loki.example.test", Secret: " token-value "}
	saved, replace, err := s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !replace || saved.AuthType != "bearer" || saved.Username != "" || s.dsSecret(saved) != "token-value" || bytes.Contains(saved.SecretEnc, []byte("token-value")) {
		t.Fatal("Loki bearer token was not trimmed/encrypted correctly")
	}
	saved.HasSecret = true
	raw, err := json.Marshal(saved)
	if err != nil || bytes.Contains(raw, []byte("token-value")) || bytes.Contains(raw, []byte("SecretEnc")) {
		t.Fatal("serialized Loki datasource exposed secret")
	}
	req.Secret = ""
	req.URL += "/"
	if _, replace, err := s.parseDSReq(&req, saved); err != nil || replace {
		t.Fatal("same Loki address without new token must preserve secret", err)
	}
	req.URL = "https://other.example.test"
	if _, _, err := s.parseDSReq(&req, saved); err == nil {
		t.Fatal("saved token forwarded to another address")
	}
	req.URL = saved.URL
	if _, _, err := s.parseDSReq(&dsReq{Name: "Loki", Type: "loki", AuthType: "basic", URL: saved.URL, Secret: "p", Username: " "}, saved); err == nil {
		t.Fatal("basic auth without username accepted")
	}
	cleared, replace, err := s.parseDSReq(&dsReq{Name: "Loki", Type: "loki", AuthType: "none", URL: saved.URL}, saved)
	if err != nil || !replace || len(cleared.SecretEnc) != 0 {
		t.Fatal("disabling Loki auth did not clear token", err)
	}
}
