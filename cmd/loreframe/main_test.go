package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/httpapi"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
	_ "modernc.org/sqlite"
)

// newTestHandler builds the full HTTP handler over a temporary store
// and the real approved catalog. Host enforcement is off (nil
// allowed hosts); the Origin check still applies.
func newTestHandler(t *testing.T) (http.Handler, *storage.Store) {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load test catalog: %v", err)
	}
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("create test work service: %v", err)
	}
	return httpapi.NewServer(svc, cat, store.DB(), nil).Handler(), store
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg := LoadConfig(func(string) string { return "" })
	if cfg.Addr != "127.0.0.1:8080" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:8080")
	}
	if cfg.DatabasePath != "./data/loreframe.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "./data/loreframe.db")
	}
	if cfg.AssetCatalogPath != "./assets/catalog.json" {
		t.Errorf("AssetCatalogPath = %q, want %q", cfg.AssetCatalogPath, "./assets/catalog.json")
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

func TestHealthEndpointOK(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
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
	handler, store := newTestHandler(t)
	_ = store.Close()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestServeShutdown(t *testing.T) {
	handler, _ := newTestHandler(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, listener, 5*time.Second) }()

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

// TestServeShutdownInFlight is the regression test for a shutdown that
// starts while a request is still running: serve must not return until
// the in-flight request finishes.
func TestServeShutdownInFlight(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/blocked", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			return
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, listener, 5*time.Second) }()

	respCh := make(chan *http.Response, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String() + "/blocked")
		if err != nil {
			t.Errorf("blocked request failed: %v", err)
			return
		}
		respCh <- resp
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		t.Fatalf("serve returned while the request was still in flight: %v", err)
	case <-time.After(500 * time.Millisecond):
		// Serve is still waiting for the in-flight request: expected.
	}
	close(release)
	select {
	case resp := <-respCh:
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("blocked request status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked request did not complete after release")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return after the request completed")
	}
}

// TestServeShutdownTimeoutForceCloses verifies that a handler ignoring
// request cancellation forces a graceful shutdown deadline and that the
// active client connection is closed before the handler is released.
func TestServeShutdownTimeoutForceCloses(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/blocked", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		defer close(finished)
		<-release // Ignore cancellation until test cleanup.
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer server.Close()
	defer func() {
		close(release)
		select {
		case <-started:
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Error("handler did not exit during cleanup")
			}
		default:
		}
	}()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, listener, 50*time.Millisecond) }()

	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	clientDone := make(chan error, 1)
	go func() {
		resp, err := client.Get("http://" + listener.Addr().String() + "/blocked")
		if resp != nil {
			_ = resp.Body.Close()
		}
		clientDone <- err
	}()
	select {
	case <-started:
	case err := <-clientDone:
		t.Fatalf("client returned before handler started: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("serve returned %v, want shutdown deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not return after the shutdown timeout")
	}

	select {
	case err := <-clientDone:
		if err == nil {
			t.Fatal("client succeeded while handler was blocked; want connection failure")
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			t.Fatalf("client timed out rather than observing a closed connection: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client connection remained open after forced shutdown")
	}
	select {
	case <-finished:
		t.Fatal("handler exited before cleanup released it")
	default:
	}
}

func TestServeListenerError(t *testing.T) {
	handler, _ := newTestHandler(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = listener.Close()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	if err := serve(context.Background(), server, listener, 5*time.Second); err == nil {
		t.Error("serve with a closed listener returned nil, want an error")
	}
}

// TestRunStartsWithMigrations verifies startup wiring: run loads the
// asset catalog, opens and migrates the database, serves, and shuts
// down cleanly on cancellation.
func TestRunStartsWithMigrations(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loreframe.db")
	cfg := Config{
		Addr:             "127.0.0.1:0",
		DatabasePath:     dbPath,
		AssetCatalogPath: filepath.Join("..", "..", "assets", "catalog.json"),
		LLMBaseURL:       "https://api.openai.com/v1",
	}
	logger := log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, logger) }()

	// Wait until migrations have committed (the version row exists),
	// which means startup is past database work and the server is
	// serving; only then cancel, so the cancel cannot land inside
	// Ping or Migrate and surface as a startup error.
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for !ready {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("run did not apply migrations")
		}
		probe, err := sql.Open("sqlite", dbPath)
		if err == nil {
			var version string
			if err := probe.QueryRow("SELECT value FROM schema_meta WHERE key = 'version'").Scan(&version); err == nil && version == "1" {
				ready = true
			}
			_ = probe.Close()
		}
		if !ready {
			time.Sleep(50 * time.Millisecond)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after cancel")
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version string
	if err := db.QueryRow("SELECT value FROM schema_meta WHERE key = 'version'").Scan(&version); err != nil {
		t.Fatalf("schema version after run: %v", err)
	}
	if version != "1" {
		t.Fatalf("schema version = %q, want 1", version)
	}
}
