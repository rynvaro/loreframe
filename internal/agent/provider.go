package agent

import (
	"errors"
	"net/http"
	"strings"
	"time"

	openai "github.com/rynvaro/axiom/adapters/openai"
)

// DefaultProviderBaseURL is the OpenAI API endpoint used when no base
// URL is configured. A local OpenAI-compatible endpoint overrides it.
const DefaultProviderBaseURL = "https://api.openai.com/v1"

// ProviderConfig is the server-side provider configuration. Values
// come from the host environment (see cmd/loreframe Config); story
// data and ordinary API callers cannot override them. APIKey is a
// credential and must never be logged, stored in work data or copied
// into a trace.
type ProviderConfig struct {
	// BaseURL is the base URL of a Chat Completions endpoint. Empty
	// selects DefaultProviderBaseURL.
	BaseURL string
	// ModelRef names the model the agent runs against. It is required:
	// a Run without a model cannot start.
	ModelRef string
	// APIKey is the bearer credential. Empty sends no Authorization
	// header, which suits local endpoints without authentication.
	APIKey string
	// DebugTrace enables the bounded HTTP trace transport that records
	// sanitized outgoing provider requests for local inspection. It
	// is off by default.
	DebugTrace bool
	// HTTPClient is the transport used for provider requests. Nil
	// selects a default client with a bounded timeout. A provided
	// client must be safe for concurrent use and must honor request
	// context cancellation.
	HTTPClient *http.Client
}

// Validate reports whether the configuration can build a provider
// model. It fails fast at construction so a bad endpoint or a missing
// model is a configuration error, not a request-time surprise. Error
// messages are fixed strings and never echo configured values.
func (c ProviderConfig) Validate() error {
	if strings.TrimSpace(c.ModelRef) == "" {
		return errors.New("agent: provider model is not configured")
	}
	// Delegate URL validation to the adapter: it rejects a bad scheme,
	// a missing host, user info, a query and a fragment with fixed
	// strings.
	if _, err := openai.New(openai.Config{BaseURL: c.BaseURL, APIKey: ""}); err != nil {
		return err
	}
	return nil
}

// buildProviderModel builds the OpenAI-compatible provider model
// from cfg. It is the single provider construction path, used by
// NewRuntime: the model is reusable and safe for concurrent use, and
// each Stream call owns its own protocol state. traces receives the
// captured debug traces when DebugTrace is enabled; a nil store
// disables capture. The HTTP client always carries the size-bound
// transport, independent of DebugTrace.
func buildProviderModel(cfg ProviderConfig, traces *TraceStore) (*openai.Model, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return openai.New(openai.Config{
		BaseURL:    cfg.BaseURL,
		APIKey:     cfg.APIKey,
		HTTPClient: providerHTTPClient(cfg, traces),
	})
}

// providerHTTPClient returns a clone of the configured HTTP client
// (or the default client) whose Transport wraps the trace/size
// transport. Cloning preserves CheckRedirect, Jar and every other
// client setting; only the Transport is replaced. The transport
// enforces the serialized-request bound on every request and
// captures outgoing bodies only when traces is non-nil; the API key
// is passed for redaction of the inspection-only copy.
func providerHTTPClient(cfg ProviderConfig, traces *TraceStore) *http.Client {
	client := cfg.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}
	cloned := *client
	cloned.Transport = NewTraceTransport(cloned.Transport, traces, cfg.APIKey)
	return &cloned
}

// defaultHTTPClient returns a client with a bounded overall timeout.
// The provider request itself is bounded by the Run invocation
// timeout; this timeout only caps a transport that ignores context
// cancellation.
func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: 130 * time.Second}
}
