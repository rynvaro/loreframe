// Command loreframe is the composition root for the LoreFrame service.
//
// T01 provides only startup wiring: configuration loading, SQLite driver
// registration, a database connectivity check and a health endpoint.
// Feature packages (work, player, agent, storage, HTTP API) land with
// their owning tasks; see docs/design/implementation-plan.md.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

// Config holds the service configuration. Values come from the environment;
// no value here is a secret, but OpenAIAPIKey must never be logged.
type Config struct {
	// Addr is the HTTP listen address, for example ":8080".
	Addr string
	// DatabasePath is the SQLite file path. The file is created on first use.
	DatabasePath string
	// OpenAIBaseURL is the OpenAI-compatible API base URL.
	OpenAIBaseURL string
	// OpenAIModel is the configured model name. Empty means no live model.
	OpenAIModel string
	// OpenAIAPIKey is the provider credential. Empty is valid for local
	// builds and tests that do not call a live provider.
	OpenAIAPIKey string
}

// LoadConfig reads configuration from the environment using getenv.
func LoadConfig(getenv func(string) string) Config {
	cfg := Config{
		Addr:          ":8080",
		DatabasePath:  "loreframe.db",
		OpenAIBaseURL: "https://api.openai.com/v1",
	}
	if v := getenv("LOREFRAME_ADDR"); v != "" {
		cfg.Addr = v
	}
	if v := getenv("LOREFRAME_DATABASE_PATH"); v != "" {
		cfg.DatabasePath = v
	}
	if v := getenv("OPENAI_BASE_URL"); v != "" {
		cfg.OpenAIBaseURL = v
	}
	if v := getenv("OPENAI_MODEL"); v != "" {
		cfg.OpenAIModel = v
	}
	cfg.OpenAIAPIKey = getenv("OPENAI_API_KEY")
	return cfg
}

// newHandler builds the HTTP handler. The health endpoint pings the
// database, so it reports the service as healthy only when startup
// connectivity still holds.
func newHandler(db *sql.DB) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := db.PingContext(r.Context()); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "unavailable"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	return mux
}

func run(ctx context.Context, cfg Config, logger *log.Logger) error {
	db, err := sql.Open("sqlite", cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	// One connection is enough for the single-user loopback service and
	// keeps SQLite locking behavior simple.
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           newHandler(db),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	logger.Printf("loreframe listening on %s (database %s)", cfg.Addr, cfg.DatabasePath)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve http: %w", err)
	}
	return nil
}

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, LoadConfig(os.Getenv), logger); err != nil {
		logger.Fatal(err)
	}
}
