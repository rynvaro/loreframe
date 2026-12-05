// Command loreframe is the composition root for the LoreFrame service.
//
// T01 provides startup wiring: configuration loading, SQLite driver
// registration, a database connectivity check and a health endpoint.
// Feature packages (work, player, agent, storage, HTTP API) land with
// their owning tasks; see docs/design/implementation-plan.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/httpapi"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

// Config holds the service configuration. Values come from the environment
// only; no .env file is loaded. Variable names follow the D7 config
// contract (docs/design/persistence-api.md). LLMAPIKey is a provider
// credential and must never be logged.
type Config struct {
	// Addr is the HTTP listen address. The service is loopback only.
	Addr string
	// DatabasePath is the SQLite file path. The file is created on first use.
	DatabasePath string
	// AssetCatalogPath is the approved asset catalog manifest. It is
	// loaded and verified at startup (D7 section 5).
	AssetCatalogPath string
	// LLMBaseURL is the OpenAI-compatible API base URL.
	LLMBaseURL string
	// LLMModel is the configured model name. Empty means no live model.
	LLMModel string
	// LLMAPIKey is the provider credential. Empty is valid for local
	// builds and tests that do not call a live provider.
	LLMAPIKey string
}

// LoadConfig reads configuration from the environment using getenv.
func LoadConfig(getenv func(string) string) Config {
	cfg := Config{
		Addr:             "127.0.0.1:8080",
		DatabasePath:     "./data/loreframe.db",
		AssetCatalogPath: "./assets/catalog.json",
		LLMBaseURL:       "https://api.openai.com/v1",
	}
	if v := getenv("LOREFRAME_ADDR"); v != "" {
		cfg.Addr = v
	}
	if v := getenv("LOREFRAME_DB_PATH"); v != "" {
		cfg.DatabasePath = v
	}
	if v := getenv("LOREFRAME_ASSET_CATALOG_PATH"); v != "" {
		cfg.AssetCatalogPath = v
	}
	if v := getenv("LLM_BASE_URL"); v != "" {
		cfg.LLMBaseURL = v
	}
	if v := getenv("LLM_MODEL"); v != "" {
		cfg.LLMModel = v
	}
	cfg.LLMAPIKey = getenv("LLM_API_KEY")
	return cfg
}

// serve runs the server until the listener fails or ctx is done. On
// cancellation it shuts down within shutdownTimeout and always joins the
// Serve goroutine before returning, so the caller never closes the
// database while Serve is still running. If graceful shutdown fails (for
// example its deadline expires), serve force-closes the server's
// connections and still joins Serve, preserving the shutdown error.
// Forced close does not guarantee in-flight handlers have exited; future
// handlers must honor request cancellation.
func serve(ctx context.Context, server *http.Server, listener net.Listener, shutdownTimeout time.Duration) error {
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			// Shutdown does not forcibly close active connections on
			// timeout, so close them explicitly before joining Serve.
			_ = server.Close()
			if serveErr := <-errCh; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				return fmt.Errorf("shutdown server: %w; serve http: %v", err, serveErr)
			}
			return fmt.Errorf("shutdown server: %w", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	}
}

func run(ctx context.Context, cfg Config, logger *log.Logger) error {
	// Validate the listen address before opening anything: an
	// unsupported bind must fail without a socket and without
	// unnecessary initialization (catalog load, database open).
	if _, err := httpapi.AllowedHostsFor(cfg.Addr); err != nil {
		return err
	}
	catalog, err := assets.Load(cfg.AssetCatalogPath)
	if err != nil {
		return fmt.Errorf("load asset catalog: %w", err)
	}
	store, err := storage.Open(ctx, cfg.DatabasePath, storage.WithCatalog(catalog))
	if err != nil {
		return err
	}
	defer store.Close()
	svc, err := work.NewWorkService(store, catalog)
	if err != nil {
		return fmt.Errorf("create work service: %w", err)
	}

	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	// Derive the final Host allowlist from the bound listener's
	// actual address: an ephemeral port (:0) binds a real port, and
	// the allowlist must name it, not port 0. The pre-bind
	// validation above already rejected unsupported binds, so this
	// cannot fail for a supported address; the listener is closed
	// on the defensive path so no post-bind failure leaves a socket
	// open.
	hosts, err := httpapi.AllowedHostsFor(listener.Addr().String())
	if err != nil {
		_ = listener.Close()
		return err
	}
	server := &http.Server{
		Handler:           httpapi.NewServer(svc, catalog, store.DB(), hosts).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	logger.Printf("loreframe listening on %s (database %s)", listener.Addr(), cfg.DatabasePath)
	return serve(ctx, server, listener, 5*time.Second)
}

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, LoadConfig(os.Getenv), logger); err != nil {
		logger.Fatal(err)
	}
}
