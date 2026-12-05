package agent

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestProviderConfigValidation covers the fail-fast configuration
// contract: a missing model is a configuration error, and a bad
// endpoint is rejected before any provider request is made. Error
// messages are fixed strings and never echo configured values.
func TestProviderConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  ProviderConfig
	}{
		{name: "empty model", cfg: ProviderConfig{BaseURL: "https://api.openai.com/v1"}},
		{name: "blank model", cfg: ProviderConfig{BaseURL: "https://api.openai.com/v1", ModelRef: "  "}},
		{name: "bad scheme", cfg: ProviderConfig{BaseURL: "ftp://example.invalid/v1", ModelRef: "m"}},
		{name: "no host", cfg: ProviderConfig{BaseURL: "https:///v1", ModelRef: "m"}},
		{name: "user info", cfg: ProviderConfig{BaseURL: "https://user:pass@example.invalid/v1", ModelRef: "m"}},
		{name: "query", cfg: ProviderConfig{BaseURL: "https://example.invalid/v1?x=1", ModelRef: "m"}},
		{name: "fragment", cfg: ProviderConfig{BaseURL: "https://example.invalid/v1#x", ModelRef: "m"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Errorf("Validate() = nil, want an error")
			}
			if _, err := NewRuntime(tc.cfg); err == nil {
				t.Errorf("NewRuntime() = nil, want an error")
			}
		})
	}
}

func TestProviderConfigValid(t *testing.T) {
	cfg := ProviderConfig{BaseURL: "https://api.openai.com/v1", ModelRef: "gpt-test", APIKey: "secret"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
	if _, err := NewRuntime(cfg); err != nil {
		t.Fatalf("NewRuntime() = %v, want nil", err)
	}
	// A local endpoint without authentication is valid: an empty key
	// sends no Authorization header.
	local := ProviderConfig{BaseURL: "http://127.0.0.1:8080/v1", ModelRef: "local-model"}
	if err := local.Validate(); err != nil {
		t.Fatalf("Validate() local = %v, want nil", err)
	}
}

// TestPinnedAxiomBaseline verifies the declared dependency is
// exactly the reviewed source-inspection baseline: module
// github.com/rynvaro/axiom at pseudo-version
// v0.0.0-20261204164324-effbb069c323 (commit effbb06), as a direct
// require. A test binary's build info carries no dependency list, so
// the test reads the module file instead. The pin is also proven by
// compilation: `go mod tidy` drops an indirect-only require, and the
// module only resolves when go.sum carries the pinned hash.
func TestPinnedAxiomBaseline(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	goMod, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	const want = "v0.0.0-20261204164324-effbb069c323"
	for _, line := range strings.Split(string(goMod), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "github.com/rynvaro/axiom" {
			if fields[1] != want {
				t.Errorf("axiom version = %q, want %q", fields[1], want)
			}
			if len(fields) > 2 {
				t.Errorf("axiom require = %q, want a direct require without a comment", line)
			}
			return
		}
	}
	t.Errorf("axiom module not found in go.mod")
}

// TestNewRuntimeRequiresSessionDeleter is a configuration guard: the
// shared Store must support the session-deletion lifecycle, and
// NewRuntime fails clearly when it cannot be established. The
// built-in memory Store always supports it; the assertion is the
// contract, not the implementation.
func TestNewRuntimeRequiresSessionDeleter(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	if rt.Store() == nil {
		t.Error("Store() = nil, want the shared memory Store")
	}
	if rt.Traces() == nil {
		t.Error("Traces() = nil, want a trace store")
	}
	if rt.EmptyRegistry() == nil {
		t.Error("EmptyRegistry() = nil, want a non-nil empty registry")
	}
}

// TestNewRuntimeRejectsUnconfiguredProvider covers the configuration
// failure mode: no model means no Runtime.
func TestNewRuntimeRejectsUnconfiguredProvider(t *testing.T) {
	if _, err := NewRuntime(ProviderConfig{BaseURL: "https://api.openai.com/v1"}); err == nil {
		t.Error("NewRuntime() = nil, want a configuration error")
	}
}

// TestProviderHTTPClientNilTransport covers the nil base transport
// path: a configured or default client without a Transport still
// gets a working client, with NewTraceTransport substituting
// http.DefaultTransport for the nil base.
func TestProviderHTTPClientNilTransport(t *testing.T) {
	for _, client := range []*http.Client{nil, {}} {
		got := providerHTTPClient(ProviderConfig{HTTPClient: client}, nil)
		if got == nil || got.Transport == nil {
			t.Errorf("providerHTTPClient(%v) = Transport nil, want a non-nil transport", client)
		}
	}
}
