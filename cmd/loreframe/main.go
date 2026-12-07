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
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/agent"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/httpapi"
	"github.com/rynvaro/loreframe/internal/player"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/storydraft"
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
	// loaded and verified at startup (D7 section 5). Empty selects the
	// built-in catalog in an embedded release.
	AssetCatalogPath string
	// LLMBaseURL is the OpenAI-compatible API base URL.
	LLMBaseURL string
	// LLMModel is the configured model name. Empty means no live model.
	LLMModel string
	// LLMAPIKey is the provider credential. Empty is valid for local
	// builds and tests that do not call a live provider.
	LLMAPIKey string
	// WebDir is the built frontend directory served by the same
	// loopback service (D7 section 10). Empty selects the built-in
	// UI in an embedded release, or disables it in a stock build.
	WebDir string
	// DebugTrace enables the bounded provider-request trace capture
	// (redacted at capture) and its exposure on the traces route.
	// It is off by default.
	DebugTrace bool
	// CreatorDiagnostics enables bounded local summaries for reconciled
	// creator Runs. It does not capture provider request or response bodies.
	CreatorDiagnostics bool
	// CreatorQueryDiagnostics opts in to displaying search terms in local
	// step logs. It has no effect without CreatorDiagnostics.
	CreatorQueryDiagnostics bool
	// SVGDiagnostics enables timing and outcome summaries for SVG attempts.
	SVGDiagnostics bool
}

// Set at build time by the embedded release wiring, nil for a stock build.
var bundledCatalog, bundledWeb fs.FS

// LoadConfig reads configuration from the environment using getenv.
func LoadConfig(getenv func(string) string) Config {
	cfg := Config{
		Addr:             "127.0.0.1:8080",
		DatabasePath:     "./data/loreframe.db",
		AssetCatalogPath: "./assets/catalog.json",
		LLMBaseURL:       "https://api.openai.com/v1",
		WebDir:           "./web/dist",
	}
	if bundledCatalog != nil {
		cfg.AssetCatalogPath = ""
	}
	if bundledWeb != nil {
		cfg.WebDir = ""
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
	if v := getenv("LOREFRAME_WEB_DIR"); v != "" {
		cfg.WebDir = v
	}
	if v := getenv("LOREFRAME_DEBUG_TRACE"); v == "1" || v == "true" {
		cfg.DebugTrace = true
	}
	if v := getenv("LOREFRAME_CREATOR_DIAGNOSTICS"); v == "1" || v == "true" {
		cfg.CreatorDiagnostics = true
	}
	if v := getenv("LOREFRAME_CREATOR_DIAGNOSTICS_QUERY"); cfg.CreatorDiagnostics && (v == "1" || v == "true") {
		cfg.CreatorQueryDiagnostics = true
	}
	if v := getenv("LOREFRAME_SVG_DIAGNOSTICS"); v == "1" || v == "true" {
		cfg.SVGDiagnostics = true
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
	var catalog *assets.Catalog
	var err error
	if cfg.AssetCatalogPath == "" && bundledCatalog != nil {
		catalog, err = assets.LoadEmbedded(bundledCatalog)
	} else {
		catalog, err = assets.Load(cfg.AssetCatalogPath)
	}
	if err != nil {
		return fmt.Errorf("load asset catalog: %w", err)
	}
	store, err := storage.Open(ctx, cfg.DatabasePath, storage.WithCatalog(catalog))
	if err != nil {
		return err
	}
	defer store.Close()
	library, err := catalog.OpenLibrary(ctx, store.DB())
	if err != nil {
		return fmt.Errorf("open asset library: %w", err)
	}
	svc, err := work.NewWorkService(store, catalog)
	if err != nil {
		return fmt.Errorf("create work service: %w", err)
	}

	// Compose the T10 session services over the shared admission
	// gate (D7 section 9: 32 retained sessions, 4 concurrent Runs,
	// 32 attempts per conversation, idle expiry, retained-byte
	// accounting). The gate is keyed by the model session identity:
	// the dialogue session ID for player conversations and the
	// creator session ID for creator conversations, so the dialogue
	// wrapper can settle reservations it only knows by dialogue ID.
	gate := admission.NewGate(admission.Config{})
	reader := workRevisionReader{svc: svc}
	var creators *agent.CreatorSessions
	var traces *agent.TraceStore
	var gated *agent.GatedDialogue
	var produce assets.VectorProducer
	var svgThinkingControl bool
	var authorize assets.AuthorizeGenerationSession
	var draftPrepare storydraft.Prepare
	if cfg.LLMModel != "" {
		rt, err := agent.NewRuntime(agent.ProviderConfig{
			BaseURL:    cfg.LLMBaseURL,
			ModelRef:   cfg.LLMModel,
			APIKey:     cfg.LLMAPIKey,
			DebugTrace: cfg.DebugTrace,
		})
		if err != nil {
			return fmt.Errorf("create agent runtime: %w", err)
		}
		var creatorOptions []agent.CreatorServiceOption
		if cfg.CreatorDiagnostics {
			logDiagnostic := func(line string) { logger.Print(line) }
			creatorOptions = append(creatorOptions,
				agent.WithCreatorDiagnostics(logDiagnostic), agent.WithCreatorStepDiagnostics(logDiagnostic))
			if cfg.CreatorQueryDiagnostics {
				creatorOptions = append(creatorOptions, agent.WithCreatorSearchQueryDiagnostics())
			}
		}
		creatorSvc, err := agent.NewCreatorService(rt, svc, store, catalog, creatorOptions...)
		if err != nil {
			return fmt.Errorf("create creator service: %w", err)
		}
		creators, err = agent.NewCreatorSessions(creatorSvc, rt, gate, nil, 0, nil)
		if err != nil {
			return fmt.Errorf("create creator sessions: %w", err)
		}
		adapter, err := agent.NewDialogueAdapter(rt, reader)
		if err != nil {
			return fmt.Errorf("create dialogue adapter: %w", err)
		}
		gated, err = agent.NewGatedDialogue(adapter, rt, gate)
		if err != nil {
			return fmt.Errorf("create gated dialogue: %w", err)
		}
		contextTokens := agent.DefaultInitializerContextTokens
		if raw := os.Getenv("LOREFRAME_STORY_INIT_CONTEXT_TOKENS"); raw != "" {
			contextTokens, err = strconv.Atoi(raw)
			if err != nil {
				return fmt.Errorf("invalid story initializer context token budget")
			}
		}
		initializer, err := agent.NewStoryInitializer(rt.Config(), library, contextTokens)
		if err != nil {
			return fmt.Errorf("create story initializer: %w", err)
		}
		draftPrepare = initializer.Prepare
		traces = rt.Traces()
		produce = rt.GenerateVector
		svgThinkingControl = rt.SupportsSVGThinkingControl()
		authorize = creators.WithGenerationSession
	} else {
		// Offline mode: no live model is configured. Play sessions
		// still work (actions and reads); dialogue and creator
		// messages fail fast with execution_failed, and creator
		// session creation fails fast the same way.
		logger.Printf("no LLM model configured (LLM_MODEL is empty); running offline: play sessions work, dialogue and creator messages are unavailable")
	}
	playerCfg := player.Config{Admission: gate, Catalog: catalog}
	if gated != nil {
		playerCfg.Dialogue = gated
		playerCfg.Reconciler = gated
	}
	playerSvc, err := player.NewService(reader, playerCfg)
	if err != nil {
		return fmt.Errorf("create player service: %w", err)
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
	generator := assets.NewGenerator(library, produce, authorize, gate.TryAcquireRun).WithThinkingControl(svgThinkingControl)
	if cfg.SVGDiagnostics {
		generator.WithDiagnosticLogger(logger)
	}
	apiServer := httpapi.NewServerWithOptions(svc, catalog, store.DB(), hosts, httpapi.ServerOptions{
		Player:          playerSvc,
		Creators:        creators,
		Traces:          traces,
		DebugTrace:      cfg.DebugTrace,
		Library:         library,
		Generator:       generator,
		WebDir:          cfg.WebDir,
		WebFS:           bundledWeb,
		Drafts:          store,
		DraftGeneration: storydraft.NewGenerationService(store, draftPrepare, gate.TryAcquireRun),
	})
	// The idle sweeper reclaims idle sessions from both services
	// once a minute. It runs on its own child context and is
	// stopped (cancelled and joined) before run returns, so it
	// never touches the store after Close — including when Serve
	// fails with the parent context still alive.
	stopSweep := startSweeper(ctx, logger, playerSvc, creators)
	server := &http.Server{
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if apiServer.WebEnabled() {
		if cfg.WebDir == "" {
			logger.Printf("serving the embedded UI on %s", listener.Addr())
		} else {
			logger.Printf("serving the built UI from %s on %s", cfg.WebDir, listener.Addr())
		}
	} else {
		logger.Printf("no built UI at %s; serving the API only on %s", cfg.WebDir, listener.Addr())
	}
	if cfg.SVGDiagnostics {
		logger.Printf("SVG_DIAG_READY listen=%s", listener.Addr())
	}
	logger.Printf("loreframe listening on %s (database %s)", listener.Addr(), cfg.DatabasePath)
	serveErr := serve(ctx, server, listener, 5*time.Second)
	stopSweep()
	return serveErr
}

// startSweeper starts the idle sweeper on its own child context
// and returns a stop function that cancels it and joins the
// goroutine. The sweeper stops only when its context is cancelled:
// stop must be called on every exit — including a Serve error with
// the parent context still alive — before returning, or run would
// block in the join forever. The child context also ends with the
// parent, so a shutdown cancels the sweeper either way.
func startSweeper(ctx context.Context, logger *log.Logger, playerSvc *player.Service, creators *agent.CreatorSessions) func() {
	sweepCtx, cancel := context.WithCancel(ctx)
	var sweepWG sync.WaitGroup
	sweepWG.Add(1)
	go func() {
		defer sweepWG.Done()
		sweepIdle(sweepCtx, logger, playerSvc, creators)
	}()
	return func() {
		cancel()
		sweepWG.Wait()
	}
}

// workRevisionReader adapts the work service to the player
// RevisionReader port. This is the application wiring boundary
// between the T04 repository and the T05 reader: only a
// revision_not_found maps to the player's ErrRevisionNotFound; any
// other read failure stays a plain error so the player reports
// execution_failed instead of a false not-found.
type workRevisionReader struct {
	svc *work.WorkService
}

func (r workRevisionReader) ReadRevision(ctx context.Context, workID, revisionID string) (*player.Revision, error) {
	rev, err := r.svc.Revision(ctx, workID, revisionID)
	if err != nil {
		var re *work.RepositoryError
		if errors.As(err, &re) && re.Code == work.CodeRevisionNotFound {
			return nil, fmt.Errorf("%w: %w", player.ErrRevisionNotFound, err)
		}
		return nil, err
	}
	return &player.Revision{WorkID: rev.WorkID, RevisionID: rev.ID, Definition: rev.Definition}, nil
}

// sweepIdle reclaims idle sessions from both services once a minute
// until ctx ends. A failed expiry is logged and retried on the next
// tick; the session stays fenced until cleanup succeeds.
func sweepIdle(ctx context.Context, logger *log.Logger, playerSvc *player.Service, creators *agent.CreatorSessions) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if failed := playerSvc.ExpireIdle(ctx); len(failed) > 0 {
				logger.Printf("idle expiry failed for play sessions: %v", failed)
			}
			if creators != nil {
				if failed := creators.ExpireIdle(ctx); len(failed) > 0 {
					logger.Printf("idle expiry failed for creator sessions: %v", failed)
				}
			}
		}
	}
}

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, LoadConfig(os.Getenv), logger); err != nil {
		logger.Fatal(err)
	}
}
