package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg := LoadConfig(func(string) string { return "" })
	if cfg.Addr != "127.0.0.1:8080" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:8080")
	}
	if cfg.DatabasePath != "./data/loreframe.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "./data/loreframe.db")
	}
	if cfg.LLMBaseURL != "https://api.openai.com/v1" {
		t.Errorf("LLMBaseURL = %q, want %q", cfg.LLMBaseURL, "https://api.openai.com/v1")
	}
	if cfg.LLMModel != "" || cfg.LLMAPIKey != "" {
		t.Errorf("model/key should default to empty, got %q/%q", cfg.LLMModel, cfg.LLMAPIKey)
	}
}

func TestLoadConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"LOREFRAME_ADDR":    "127.0.0.1:9000",
		"LOREFRAME_DB_PATH": "/tmp/test.db",
		"LLM_BASE_URL":      "http://localhost:8081/v1",
		"LLM_MODEL":         "test-model",
		"LLM_API_KEY":       "test-key",
	}
	cfg := LoadConfig(func(key string) string { return env[key] })
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9000")
	}
	if cfg.DatabasePath != "/tmp/test.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "/tmp/test.db")
	}
	if cfg.LLMBaseURL != "http://localhost:8081/v1" {
		t.Errorf("LLMBaseURL = %q, want %q", cfg.LLMBaseURL, "http://localhost:8081/v1")
	}
	if cfg.LLMModel != "test-model" || cfg.LLMAPIKey != "test-key" {
		t.Errorf("model/key = %q/%q, want %q/%q", cfg.LLMModel, cfg.LLMAPIKey, "test-model", "test-key")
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

func TestServeShutdown(t *testing.T) {
	db := openTestDB(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: newHandler(db), ReadHeaderTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, listener) }()

	// Wait until the server answers before cancelling, so the test
	// exercises shutdown of a live server rather than of a startup race.
	healthURL := "http://" + listener.Addr().String() + "/healthz"
	client := &http.Client{Timeout: time.Second}
	healthy := false
	for i := 0; i < 50 && !healthy; i++ {
		resp, err := client.Get(healthURL)
		if err == nil && resp.StatusCode == http.StatusOK {
			healthy = true
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		cancel()
		t.Fatal("server did not become healthy")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return after cancel")
	}
	if conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second); err == nil {
		_ = conn.Close()
		t.Error("listener still accepting connections after shutdown")
	}
}

func TestServeListenerError(t *testing.T) {
	db := openTestDB(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = listener.Close()
	server := &http.Server{Handler: newHandler(db), ReadHeaderTimeout: 5 * time.Second}
	if err := serve(context.Background(), server, listener); err == nil {
		t.Error("serve with a closed listener returned nil, want an error")
	}
}
