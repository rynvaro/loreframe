package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/assets"
)

func TestVectorRunFailureDistinguishesKernelDeadlines(t *testing.T) {
	for _, tc := range []struct {
		code     domain.ErrorCode
		message  string
		timedOut bool
	}{
		{domain.ErrorModel, "model invocation timed out", true},
		{domain.ErrorLimitExceeded, "run deadline exceeded", true},
		{domain.ErrorModel, "model invocation failed", false},
		{domain.ErrorLimitExceeded, "step limit exceeded", false},
		{domain.ErrorTool, "model invocation timed out", false},
	} {
		failure := &domain.RunError{Code: tc.code, Message: tc.message}
		if got := errors.Is(vectorRunFailure(failure), context.DeadlineExceeded); got != tc.timedOut {
			t.Errorf("%s: %q, deadline = %t, want %t", tc.code, tc.message, got, tc.timedOut)
		}
	}
}

func TestGenerationInputBoundBeforeAdmissionAndExactProviderEncoding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	f := newDiscoveryFixture(t, ctx)
	var calls atomic.Int32
	wire := make(chan string, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		var request wireRequest
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wire <- request.lastUserText()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseTextAnswer("No drawing submitted.")))
	}))
	t.Cleanup(provider.Close)
	rt := testRuntime(t, &fixtureServer{server: provider}, false)
	generator := assets.NewGenerator(f.library, rt.GenerateVector, nil, nil)
	if assets.MaxGenerationModelInputBytes > MaxInputBytes {
		t.Fatal("preflight ceiling exceeds the runtime input ceiling")
	}

	// 16 distinct 64-scalar names encoded in four bytes per scalar.
	names := make([]string, 16)
	for i := range names {
		names[i] = strings.Repeat(string(rune(0x10428+i)), 64)
	}
	intent := assets.GenerationIntent{Brief: strings.Repeat("&", 2000), Constraints: assets.GenerationConstraints{
		Width: 1600, Height: 1600, AnchorNames: names,
		Metadata: assets.Metadata{Name: strings.Repeat("𐐨", 80), Style: strings.Repeat("𐐨", 64), Role: "background"},
	}}
	// U+2028 is escaped by JSON even with HTML escaping off. Along
	// with the longest names this must fail before attempt admission.
	over := intent
	over.Brief = "x" + strings.Repeat("\u2028", 1999)
	overID := "overlong"
	var problem *assets.LibraryError
	if _, err := generator.Generate(ctx, "", "", overID, over); !errors.As(err, &problem) ||
		problem.Code != "generation_input_too_large" || calls.Load() != 0 {
		t.Fatalf("oversized generation = %v, calls=%d", err, calls.Load())
	}
	if _, err := generator.Status(ctx, "", overID); !errors.As(err, &problem) || problem.Code != "asset_operation_not_found" {
		t.Fatalf("preflight created a ledger row: %v", err)
	}

	accepted, err := generator.Generate(ctx, "", "", "accepted", intent)
	if err != nil || accepted.Outcome.Attempt != "inactive" || calls.Load() != 1 {
		t.Fatalf("valid maximum fields did not reach model: %+v %v calls=%d", accepted, err, calls.Load())
	}
	want, err := intent.ModelInput()
	if err != nil {
		t.Fatal(err)
	}
	actual := <-wire
	if actual != want || len(actual) > MaxInputBytes {
		t.Fatalf("preflight and provider model contents differ, lengths %d/%d", len(want), len(actual))
	}
	var decoded struct {
		Brief string   `json:"brief"`
		Names []string `json:"anchorNames"`
	}
	if err := json.Unmarshal([]byte(actual), &decoded); err != nil || decoded.Brief != intent.Brief || !slices.Equal(decoded.Names, names) {
		t.Fatal("model input truncated or changed the confirmed user data", err)
	}
}
