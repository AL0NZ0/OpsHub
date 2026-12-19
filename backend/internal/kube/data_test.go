package kube

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// 列表接口只能返回 Secret 元信息与 key 名，绝不能再携带解码后的值。
func TestSecretsListDoesNotExposeValues(t *testing.T) {
	const plain = "s3cr3t-value-123"
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/secrets" {
			t.Fatalf("unexpected request %v", r.URL)
		}
		body := `{"items":[{
			"metadata":{"name":"db-credentials","namespace":"default","creationTimestamp":"2026-12-18T02:00:00Z"},
			"type":"Opaque",
			"data":{
				"username":"` + base64.StdEncoding.EncodeToString([]byte("ops-admin")) + `",
				"password":"` + base64.StdEncoding.EncodeToString([]byte(plain)) + `"
			}
		}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	items, err := Secrets(t.Context(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("want 1 item, got %d", len(items))
	}
	item := items[0]
	if _, exists := item["dataPreview"]; exists {
		t.Fatalf("secret list must not contain dataPreview: %#v", item)
	}
	if item["dataCount"] != 2 {
		t.Fatalf("dataCount=%v", item["dataCount"])
	}
	keys, _ := item["keys"].([]string)
	if len(keys) != 2 || keys[0] != "password" || keys[1] != "username" {
		t.Fatalf("keys should be sorted metadata only, got %#v", item["keys"])
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), plain) || strings.Contains(string(raw), "ops-admin") || strings.Contains(string(raw), "value") {
		t.Fatalf("list response leaked secret values: %s", raw)
	}
}

// 详情接口仍按需返回解码后的条目，供「查看数据」抽屉使用。
func TestGetResourceDataDecodesSecret(t *testing.T) {
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/namespaces/default/secrets/db-credentials" {
			t.Fatalf("unexpected request %v", r.URL)
		}
		body := `{
			"metadata":{"name":"db-credentials","namespace":"default"},
			"type":"Opaque",
			"data":{
				"username":"` + base64.StdEncoding.EncodeToString([]byte("ops-admin")) + `",
				"ca.crt":"` + base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0x02}) + `"
			}
		}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	data, err := GetResourceData(t.Context(), c, "secrets", "default", "db-credentials")
	if err != nil {
		t.Fatal(err)
	}
	if data.Kind != "Secret" || data.Type != "Opaque" || len(data.Entries) != 2 {
		t.Fatalf("unexpected data: %#v", data)
	}
	// entries 按 key 排序：ca.crt 在前、username 在后
	if data.Entries[0].Key != "ca.crt" || !data.Entries[0].Binary || data.Entries[0].Value != "" {
		t.Fatalf("binary entry should not expose text value: %#v", data.Entries[0])
	}
	if data.Entries[1].Key != "username" || data.Entries[1].Binary || data.Entries[1].Value != "ops-admin" {
		t.Fatalf("text entry should be decoded: %#v", data.Entries[1])
	}
}
