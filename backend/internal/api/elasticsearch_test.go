package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"opshub/internal/crypto"
)

func TestParseElasticsearchOptions(t *testing.T) {
	s := &Server{}
	req := dsReq{Name: "Logs", Type: "elasticsearch", URL: "https://search.example.test/proxy/api/v1/"}
	ds, _, err := s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.URL != "https://search.example.test/proxy/api/v1" || ds.Extra["indexPattern"] != "dw_syslog_*" ||
		ds.Extra["timeField"] != "@timestamp" || ds.Extra["messageField"] != "message" {
		t.Fatal("unexpected Elasticsearch defaults or proxy base URL")
	}

	req.Extra = map[string]any{
		"indexPattern": " service-logs-* ", "timeField": "event.created", "messageField": "log.original",
		"timeoutSeconds": float64(12), "headers": map[string]any{"X-Tenant": "team-a"},
		"unknown": "ignored",
	}
	ds, _, err = s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	headers, _ := ds.Extra["headers"].(map[string]string)
	if ds.Extra["indexPattern"] != "service-logs-*" || ds.Extra["timeField"] != "event.created" ||
		ds.Extra["messageField"] != "log.original" || ds.Extra["timeoutSeconds"] != 12 ||
		headers["X-Tenant"] != "team-a" || ds.Extra["unknown"] != nil {
		t.Fatal("ES options or ordinary connection options lost")
	}
}

func TestParseElasticsearchRejectsUnsafeInput(t *testing.T) {
	s := &Server{}
	for _, url := range []string{
		"https://user:private-value@search.example.test",
		"https://search.example.test?api_key=private-value",
		"https://search.example.test#private-value",
	} {
		req := dsReq{Name: "Logs", Type: "elasticsearch", URL: url}
		if _, _, err := s.parseDSReq(&req, nil); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Error("unsafe URL was accepted or reflected in an error")
		}
	}
	for _, header := range []string{"Authorization", "proxy-authorization", "Cookie", "X-Auth-Token", "X-Api_Key", "X-Secret", "X-Password", "Credentials"} {
		t.Run(header, func(t *testing.T) {
			req := dsReq{Name: "Logs", Type: "elasticsearch", URL: "https://search.example.test",
				Extra: map[string]any{"headers": map[string]any{header: "private-value"}}}
			if _, _, err := s.parseDSReq(&req, nil); err == nil || strings.Contains(err.Error(), "private-value") {
				t.Error("sensitive header was accepted or reflected in an error")
			}
		})
	}
}

func TestElasticsearchAPIKeyLifecycle(t *testing.T) {
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{box: box}
	req := dsReq{Name: "Logs", Type: "elasticsearch", AuthType: "apikey", URL: "https://search.example.test"}
	if _, _, err := s.parseDSReq(&req, nil); err == nil {
		t.Fatal("missing API key accepted")
	}
	req.Secret = base64.StdEncoding.EncodeToString([]byte("fixture-id:fixture-value"))
	saved, replace, err := s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !replace || saved.AuthType != "apikey" || string(saved.SecretEnc) == req.Secret || s.dsSecret(saved) != req.Secret {
		t.Fatal("API key was not encrypted correctly")
	}
	saved.HasSecret = true // normally computed in the store
	raw, err := json.Marshal(saved)
	if err != nil || bytes.Contains(raw, []byte(req.Secret)) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(saved.SecretEnc))) {
		t.Fatal("serialized response exposed the API key or its ciphertext")
	}
	req.Secret = ""
	req.URL += "/"
	if _, replace, err := s.parseDSReq(&req, saved); err != nil || replace {
		t.Fatal("editing the same address without a new key must preserve the saved key")
	}
	req.URL = "https://other.example.test"
	if _, _, err := s.parseDSReq(&req, saved); err == nil {
		t.Fatal("saved API key could be forwarded to another server")
	}
	req.URL = saved.URL
	req.AuthType = "bearer"
	if _, _, err := s.parseDSReq(&req, saved); err == nil {
		t.Fatal("switching authentication type reused an API key")
	}
	req.AuthType = "none"
	cleared, replace, err := s.parseDSReq(&req, saved)
	if err != nil || !replace || len(cleared.SecretEnc) != 0 {
		t.Fatal("disabling authentication did not clear the API key")
	}
}

func TestPrometheusOptionsUnaffectedByElasticsearch(t *testing.T) {
	s := &Server{}
	req := dsReq{Name: "Metrics", URL: "prom.example.test/api/v1/", Extra: map[string]any{"indexPattern": "private-*", "timeoutSeconds": float64(9)}}
	ds, _, err := s.parseDSReq(&req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Type != "prometheus" || ds.URL != "http://prom.example.test" || len(ds.Extra) != 1 || ds.Extra["timeoutSeconds"] != 9 {
		t.Fatal("default Prometheus settings or option isolation changed")
	}
	req.AuthType = "apikey"
	if _, _, err := s.parseDSReq(&req, nil); err == nil {
		t.Error("Prometheus accepted ES-only authentication")
	}
}
