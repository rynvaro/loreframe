package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg := LoadConfig(func(string) string { return "" })
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, ":8080")
	}
	if cfg.DatabasePath != "loreframe.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "loreframe.db")
	}
	if cfg.OpenAIBaseURL != "https://api.openai.com/v1" {
		t.Errorf("OpenAIBaseURL = %q, want %q", cfg.OpenAIBaseURL, "https://api.openai.com/v1")
	}
	if cfg.OpenAIModel != "" || cfg.OpenAIAPIKey != "" {
		t.Errorf("model/key should default to empty, got %q/%q", cfg.OpenAIModel, cfg.OpenAIAPIKey)
	}
}

func TestLoadConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"LOREFRAME_ADDR":          "127.0.0.1:9000",
		"LOREFRAME_DATABASE_PATH": "/tmp/test.db",
		"OPENAI_BASE_URL":         "http://localhost:8081/v1",
		"OPENAI_MODEL":            "test-model",
		"OPENAI_API_KEY":          "test-key",
	}
	cfg := LoadConfig(func(key string) string { return env[key] })
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9000")
	}
	if cfg.DatabasePath != "/tmp/test.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "/tmp/test.db")
	}
	if cfg.OpenAIBaseURL != "http://localhost:8081/v1" {
		t.Errorf("OpenAIBaseURL = %q, want %q", cfg.OpenAIBaseURL, "http://localhost:8081/v1")
	}
	if cfg.OpenAIModel != "test-model" || cfg.OpenAIAPIKey != "test-key" {
		t.Errorf("model/key = %q/%q, want %q/%q", cfg.OpenAIModel, cfg.OpenAIAPIKey, "test-model", "test-key")
	}
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestHealthEndpointOK(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler(openTestDB(t)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("status = %q, want %q", body["status"], "ok")
	}
}

func TestHealthEndpointUnavailable(t *testing.T) {
	db := openTestDB(t)
	_ = db.Close()
	rec := httptest.NewRecorder()
	newHandler(db).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}
