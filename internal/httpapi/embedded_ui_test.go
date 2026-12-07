package httpapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedUIUsesExistingRouteBoundaries(t *testing.T) {
	frontend := fstest.MapFS{
		"index.html":  {Data: []byte("<html>embedded shell</html>")},
		"assets/a.js": {Data: []byte("export {};")},
	}
	srv := NewServerWithOptions(nil, nil, nil, []string{"localhost"}, ServerOptions{WebFS: frontend})
	for _, tc := range []struct {
		method, path, host string
		status             int
		body               string
	}{
		{"GET", "/", "localhost", 200, "embedded shell"},
		{"GET", "/studio", "localhost", 200, "embedded shell"},
		{"GET", "/assets/a.js", "localhost", 200, "export {};"},
		{"HEAD", "/assets/a.js", "localhost", 200, ""},
		{"GET", "/assets/missing.js", "localhost", 404, ""},
		{"GET", "/api/missing", "localhost", 404, ""},
		{"GET", "/", "external.invalid", 403, ""},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) ||
			(tc.method == http.MethodHead && w.Body.Len() != 0) ||
			(tc.status != 200 && strings.Contains(w.Body.String(), "embedded shell")) {
			t.Errorf("%s %s: %d %q", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	override := NewServerWithOptions(nil, nil, nil, nil, ServerOptions{
		WebFS: frontend, WebDir: filepath.Join(t.TempDir(), "missing"),
	})
	if override.WebEnabled() {
		t.Fatal("an explicit missing directory must not silently serve embedded content")
	}
}
