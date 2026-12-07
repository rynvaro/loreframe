package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/httpapi"
	"github.com/rynvaro/loreframe/internal/player"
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
	wantCatalog, wantWeb := "./assets/catalog.json", "./web/dist"
	if bundledCatalog != nil {
		wantCatalog = ""
	}
	if bundledWeb != nil {
		wantWeb = ""
	}
	if cfg.AssetCatalogPath != wantCatalog || cfg.WebDir != wantWeb {
		t.Errorf("content paths = %q, %q; want %q, %q", cfg.AssetCatalogPath, cfg.WebDir, wantCatalog, wantWeb)
	}
	if cfg.LLMBaseURL != "https://api.openai.com/v1" {
		t.Errorf("LLMBaseURL = %q, want %q", cfg.LLMBaseURL, "https://api.openai.com/v1")
	}
	if cfg.LLMModel != "" || cfg.LLMAPIKey != "" {
		t.Errorf("model/key should default to empty, got %q/%q", cfg.LLMModel, cfg.LLMAPIKey)
	}
	if cfg.CreatorDiagnostics || cfg.CreatorQueryDiagnostics || cfg.SVGDiagnostics {
		t.Error("diagnostics should default to false")
	}
}

func TestLoadConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"LOREFRAME_ADDR":                      "127.0.0.1:9000",
		"LOREFRAME_DB_PATH":                   "/tmp/test.db",
		"LOREFRAME_WEB_DIR":                   "/tmp/web",
		"LOREFRAME_DEBUG_TRACE":               "true",
		"LOREFRAME_CREATOR_DIAGNOSTICS":       "1",
		"LOREFRAME_CREATOR_DIAGNOSTICS_QUERY": "1",
		"LOREFRAME_SVG_DIAGNOSTICS":           "1",
		"LLM_BASE_URL":                        "http://localhost:8081/v1",
		"LLM_MODEL":                           "test-model",
		"LLM_API_KEY":                         "test-key",
	}
	cfg := LoadConfig(func(key string) string { return env[key] })
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9000")
	}
	if cfg.DatabasePath != "/tmp/test.db" {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, "/tmp/test.db")
	}
	if cfg.WebDir != "/tmp/web" {
		t.Errorf("WebDir = %q, want %q", cfg.WebDir, "/tmp/web")
	}
	if !cfg.DebugTrace {
		t.Error("DebugTrace = false, want true")
	}
	if !cfg.CreatorDiagnostics || !cfg.CreatorQueryDiagnostics || !cfg.SVGDiagnostics {
		t.Error("diagnostics were not enabled by the environment")
	}
	if cfg.LLMBaseURL != "http://localhost:8081/v1" {
		t.Errorf("LLMBaseURL = %q, want %q", cfg.LLMBaseURL, "http://localhost:8081/v1")
	}
	if cfg.LLMModel != "test-model" || cfg.LLMAPIKey != "test-key" {
		t.Errorf("model/key = %q/%q, want %q/%q", cfg.LLMModel, cfg.LLMAPIKey, "test-model", "test-key")
	}
}

func TestCreatorQueryDiagnosticsRequiresStepDiagnostics(t *testing.T) {
	cfg := LoadConfig(func(key string) string {
		if key == "LOREFRAME_CREATOR_DIAGNOSTICS_QUERY" {
			return "1"
		}
		return ""
	})
	if cfg.CreatorQueryDiagnostics || cfg.CreatorDiagnostics {
		t.Fatal("enabling query output alone must not enable diagnostic logging")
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

// TestSweeperStopsWithLiveParentContext is the regression for the
// run() hang: the sweeper must stop when its stop function is
// called, even while the parent context is still alive. A Serve
// error returns with ctx alive; the old code joined a sweeper that
// only exits on ctx done, so run never returned.
func TestSweeperStopsWithLiveParentContext(t *testing.T) {
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load test catalog: %v", err)
	}
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	defer store.Close()
	svc, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("create test work service: %v", err)
	}
	playerSvc, err := player.NewService(workRevisionReader{svc: svc}, player.Config{})
	if err != nil {
		t.Fatalf("create test player service: %v", err)
	}
	logger := log.New(io.Discard, "", 0)
	ctx := context.Background() // Never cancelled: the Serve-error case.
	stop := startSweeper(ctx, logger, playerSvc, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not return within 5s with a live parent context")
	}
	// Stopping twice is safe.
	stop()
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

	// Wait for the migrated schema and library bootstrap before cancelling.
	// Cancellation must not interrupt Ping, migration or cursor seeding.
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for !ready {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("run did not apply migrations")
		}
		probe, err := sql.Open("sqlite", dbPath)
		if err == nil {
			var version, keyBytes int
			if err := probe.QueryRow(`SELECT m.value, length(s.value) FROM schema_meta m CROSS JOIN library_settings s
				WHERE m.key = 'version' AND s.key = 'cursor_key'`).Scan(&version, &keyBytes); err == nil &&
				version == storage.LatestSchemaVersion && keyBytes == 32 {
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
	if version != fmt.Sprint(storage.LatestSchemaVersion) {
		t.Fatalf("schema version = %q, want %d", version, storage.LatestSchemaVersion)
	}
}

// TestRunRejectsUnsupportedBindWithoutListening is the re-review
// regression for PR #38 finding 2: startup must validate the listen
// address before binding it. An unsupported bind must fail without
// opening a socket: after run returns the error, the same address
// must be free to bind again. (Before the fix, run bound the socket
// first and returned without closing it, so the second Listen failed
// with "address already in use".)
func TestRunRejectsUnsupportedBindWithoutListening(t *testing.T) {
	// Pick a free port first so the leak is observable.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()

	dir := t.TempDir()
	cfg := Config{
		Addr:             fmt.Sprintf("0.0.0.0:%d", port),
		DatabasePath:     filepath.Join(dir, "loreframe.db"),
		AssetCatalogPath: filepath.Join("..", "..", "assets", "catalog.json"),
		LLMBaseURL:       "https://api.openai.com/v1",
	}
	err = run(context.Background(), cfg, log.New(io.Discard, "", 0))
	if err == nil {
		t.Fatal("run with an unsupported bind returned nil, want an error")
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		t.Fatalf("port %d still bound after failed run: %v", port, err)
	}
	_ = ln.Close()
}

// lockedBuffer is a bytes.Buffer safe for concurrent use by the
// run goroutine (writing through log.Logger) and the test goroutine
// (polling for the startup line). log.Logger's own mutex serializes
// its writes but does not protect direct reads of the buffer, so
// both sides go through this lock.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns a snapshot of the buffered log.
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRunRealSocketHostEnforcement is the re-review regression for
// PR #38 finding 2 (and finding 1 over a real socket): run derives
// the final Host allowlist from the bound listener's actual port, so
// an ephemeral port (:0) enforces the real port. The test reads the
// actual port from the startup log, then drives a write and a read
// with an allowed Host and with a forbidden Host.
func TestRunRealSocketHostEnforcement(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Addr:               "127.0.0.1:0",
		DatabasePath:       filepath.Join(dir, "loreframe.db"),
		AssetCatalogPath:   filepath.Join("..", "..", "assets", "catalog.json"),
		LLMBaseURL:         "https://api.openai.com/v1",
		CreatorDiagnostics: true,
	}
	logBuf := &lockedBuffer{}
	logger := log.New(logBuf, "", log.LstdFlags)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, logger) }()

	// stopRun cancels the run context and waits for the run
	// goroutine to return, so no goroutine writes to the log
	// buffer after the test stops reading it. The wait is
	// bounded: a run that does not shut down fails the test
	// instead of hanging it.
	stopRun := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	}

	// The startup log names the actual bound port (never :0).
	var port int
	deadline := time.Now().Add(10 * time.Second)
	for port == 0 {
		if time.Now().After(deadline) {
			stopRun()
			t.Fatalf("run did not log a bound address; log = %q", logBuf.String())
		}
		if s := logBuf.String(); s != "" {
			if idx := strings.Index(s, "loreframe listening on 127.0.0.1:"); idx >= 0 {
				rest := s[idx+len("loreframe listening on 127.0.0.1:"):]
				if _, err := fmt.Sscanf(rest, "%d", &port); err != nil {
					stopRun()
					t.Fatalf("parse bound port from %q: %v", rest, err)
				}
			}
		}
		if port == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}

	if strings.Contains(logBuf.String(), "SVG_DIAG_READY") {
		t.Error("Creator diagnostics alone must not enable SVG diagnostics")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	doReq := func(method, path, host, body string) (int, []byte) {
		// Retry until the server accepts connections: the log line
		// is printed just before Serve starts.
		var lastErr error
		for end := time.Now().Add(5 * time.Second); ; {
			var reader io.Reader
			if body != "" {
				// A fresh reader per attempt: the previous
				// transport attempt may have consumed it.
				reader = strings.NewReader(body)
			}
			req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), reader)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Host = host
			resp, err := client.Do(req)
			if err != nil {
				lastErr = err
				if time.Now().After(end) {
					t.Fatalf("request %s %s: %v", method, path, lastErr)
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			return resp.StatusCode, data
		}
	}
	allowed := fmt.Sprintf("127.0.0.1:%d", port)
	forbidden := fmt.Sprintf("attacker.example:%d", port)
	body := `{"requestId":"sock-1","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`

	// A write on the actual bound port is allowed.
	if code, data := doReq(http.MethodPost, "/api/works", allowed, body); code != http.StatusCreated {
		t.Fatalf("allowed write: status = %d, body = %s", code, data)
	}
	// The same write and read with a forbidden Host are rejected.
	if code, _ := doReq(http.MethodPost, "/api/works", forbidden, body); code != http.StatusForbidden {
		t.Errorf("forbidden write: status = %d, want 403", code)
	}
	if code, _ := doReq(http.MethodGet, "/api/works", forbidden, ""); code != http.StatusForbidden {
		t.Errorf("forbidden read: status = %d, want 403", code)
	}
	if code, _ := doReq(http.MethodGet, "/api/works", allowed, ""); code != http.StatusOK {
		t.Errorf("allowed read: status = %d, want 200", code)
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
}

// TestRunServesSessionsOffline is the T10 composition smoke test:
// run() boots offline (no LLM_MODEL) with a built UI directory and
// serves the full session API on the loopback socket. Play sessions
// work (create, read); dialogue messages and creator session
// creation fail fast with execution_failed; the built UI is served
// from the same service; shutdown is clean.
func TestRunServesSessionsOffline(t *testing.T) {
	dir := t.TempDir()
	webDir := filepath.Join(dir, "web", "dist")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatalf("mkdir web dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>UI</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	cfg := Config{
		Addr:             "127.0.0.1:0",
		DatabasePath:     filepath.Join(dir, "loreframe.db"),
		AssetCatalogPath: filepath.Join("..", "..", "assets", "catalog.json"),
		LLMBaseURL:       "https://api.openai.com/v1",
		WebDir:           webDir,
		SVGDiagnostics:   true,
	}
	logBuf := &lockedBuffer{}
	logger := log.New(logBuf, "", log.LstdFlags)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, logger) }()

	stopRun := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	}

	var port int
	deadline := time.Now().Add(10 * time.Second)
	for port == 0 {
		if time.Now().After(deadline) {
			stopRun()
			t.Fatalf("run did not log a bound address; log = %q", logBuf.String())
		}
		if s := logBuf.String(); s != "" {
			if idx := strings.Index(s, "loreframe listening on 127.0.0.1:"); idx >= 0 {
				rest := s[idx+len("loreframe listening on 127.0.0.1:"):]
				if _, err := fmt.Sscanf(rest, "%d", &port); err != nil {
					stopRun()
					t.Fatalf("parse bound port from %q: %v", rest, err)
				}
			}
		}
		if port == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !strings.Contains(logBuf.String(), fmt.Sprintf("SVG_DIAG_READY listen=127.0.0.1:%d", port)) {
		t.Error("startup did not confirm enabled SVG diagnostics and the actual bound address")
	}
	if !strings.Contains(logBuf.String(), "serving the built UI from") {
		t.Errorf("startup log = %q, want the UI-serving line", logBuf.String())
	}

	client := &http.Client{Timeout: 5 * time.Second}
	doReq := func(method, path, body string) (int, []byte) {
		var lastErr error
		for end := time.Now().Add(5 * time.Second); ; {
			var reader io.Reader
			if body != "" {
				reader = strings.NewReader(body)
			}
			req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), reader)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				lastErr = err
				if time.Now().After(end) {
					t.Fatalf("request %s %s: %v", method, path, lastErr)
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			return resp.StatusCode, data
		}
	}

	// The built UI is served from the same service.
	if code, data := doReq(http.MethodGet, "/", ""); code != http.StatusOK || string(data) != "<html>UI</html>" {
		t.Fatalf("GET /: status = %d, body = %s", code, data)
	}
	// Create a work, then a play session for it.
	workBody := `{"requestId":"run-1","title":"T","character":{"name":"Mira","persona":"P"},"opening":"Hi."}`
	code, data := doReq(http.MethodPost, "/api/works", workBody)
	if code != http.StatusCreated {
		t.Fatalf("create work: status = %d, body = %s", code, data)
	}
	var created struct {
		WorkID     string `json:"workId"`
		RevisionID string `json:"revisionId"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatalf("decode created work: %v", err)
	}
	code, data = doReq(http.MethodPost, "/api/play-sessions",
		`{"requestId":"run-1-play","workId":"`+created.WorkID+`","revisionId":"`+created.RevisionID+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create play session: status = %d, body = %s", code, data)
	}
	var started struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(data, &started); err != nil {
		t.Fatalf("decode play session: %v", err)
	}
	code, data = doReq(http.MethodGet, "/api/play-sessions/"+started.SessionID, "")
	if code != http.StatusOK {
		t.Fatalf("read play session: status = %d, body = %s", code, data)
	}
	// A dialogue message fails fast offline.
	code, data = doReq(http.MethodPost, "/api/play-sessions/"+started.SessionID+"/messages",
		`{"requestId":"run-1-msg","expectedStateSequence":0,"input":"hello"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("offline message: status = %d, body = %s", code, data)
	}
	var envErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &envErr); err != nil || envErr.Error.Code != "execution_failed" {
		t.Fatalf("offline message envelope = %s, want execution_failed", data)
	}
	// Creator session creation fails fast offline.
	code, data = doReq(http.MethodPost, "/api/works/"+created.WorkID+"/creator-sessions", `{"requestId":"run-1-creator"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("offline creator create: status = %d, body = %s", code, data)
	}
	if err := json.Unmarshal(data, &envErr); err != nil || envErr.Error.Code != "execution_failed" {
		t.Fatalf("offline creator envelope = %s, want execution_failed", data)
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
}
