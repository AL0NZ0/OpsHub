package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"opshub/internal/config"
)

func TestStaticRevalidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{"index.html": "entry", "assets/app-abcd1234.js": "script"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(&config.Config{StaticDir: dir}, nil, nil, nil).Handler()
	for _, tc := range []struct {
		path, content, cache string
		code                 int
	}{
		{"/", "entry", "no-cache", 200},
		{"/clusters/example/overview", "entry", "no-cache", 200},
		{"/assets/app-abcd1234.js", "script", "public, max-age=31536000, immutable", 200},
		{"/assets/missing.js", "", "", 404},
	} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.code || w.Header().Get("Cache-Control") != tc.cache || (tc.code == 200 && w.Body.String() != tc.content) {
			t.Errorf("%s: status=%d headers=%v body=%q", tc.path, w.Code, w.Header(), w.Body.String())
		}
	}
}
