package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

type vectorDeadlineTransport func(*http.Request) (*http.Response, error)

func (f vectorDeadlineTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSVGGenerationAllowsSixtySecondModelInvocation(t *testing.T) {
	f := newDiscoveryFixture(t, context.Background())
	var modelBudget, attemptBudget time.Duration
	transport := vectorDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		deadline, _ := req.Context().Deadline()
		modelBudget = time.Until(deadline)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseTextAnswer("No drawing submitted."))),
		}, nil
	})
	rt, err := NewRuntime(ProviderConfig{
		BaseURL: "http://127.0.0.1", ModelRef: "test-model",
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatal(err)
	}
	produce := func(ctx context.Context, intent assets.GenerationIntent, publish assets.VectorPublisher) error {
		deadline, _ := ctx.Deadline()
		attemptBudget = time.Until(deadline)
		return rt.GenerateVector(ctx, intent, publish)
	}
	generator := assets.NewGenerator(f.library, produce, nil, nil)
	intent := assets.GenerationIntent{Brief: "Draw a circle.", Constraints: assets.GenerationConstraints{
		Width: 64, Height: 64, Metadata: assets.Metadata{Name: "Circle", Role: "background"},
	}}
	// Use the actual context passed through the host and kernel instead
	// of sleeping for a model timeout to check that neither cuts it short.
	if status, err := generator.Generate(context.Background(), "", "", "svg-budget", intent); err != nil ||
		status.Outcome.Failure != "no_valid_drawing" {
		t.Fatalf("generation = %+v, %v", status, err)
	}
	if modelBudget <= 55*time.Second || modelBudget > 60*time.Second {
		t.Errorf("model budget = %s, want about 60s", modelBudget)
	}
	if attemptBudget <= 70*time.Second || attemptBudget > 75*time.Second {
		t.Errorf("host attempt budget = %s, want about 75s", attemptBudget)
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

func TestSVGDiagnosticsSeparateModelValidationAndRegistration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		geometry string
		enabled  bool
		want     []string
	}{
		{"saved", "[0,0,8,8]", true, []string{"outcome=committed", "failure=none", "model_steps=2", "tool_steps=1", "validation_calls=1", "validation_failures=0", "registration_calls=1", "registration_failures=0"}},
		{"invalid", "[0,0,99,99]", true, []string{"outcome=pending", "failure=no_valid_drawing", "model_steps=2", "tool_steps=1", "validation_calls=1", "validation_failures=1", "registration_calls=0", "publish_failures=1"}},
		{"disabled", "[0,0,8,8]", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			f := newDiscoveryFixture(t, ctx)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var request wireRequest
				if json.NewDecoder(req.Body).Decode(&request) != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				reply := sseTextAnswer("private-provider-reply")
				if !request.hasToolMessage() {
					reply = sseToolCallAnswer("private-tool-id", ToolGenerateAsset,
						`{"groups":[{"name":"private-group","shapes":[{"kind":"rect","color":"#112233","values":`+tc.geometry+`}]}]}`)
				}
				if tc.name == "saved" && !request.hasToolMessage() {
					// Usage arrives after the tool finish frame.
					usage := `data: {"choices":[],"usage":{"prompt_tokens":500,"completion_tokens":321,"total_tokens":821}}` + "\n\n"
					reply = strings.TrimSuffix(reply, sseDoneFrame) + usage + sseDoneFrame
				}
				_, _ = w.Write([]byte(reply))
			}))
			t.Cleanup(provider.Close)
			rt := testRuntime(t, &fixtureServer{server: provider}, false)
			var output bytes.Buffer
			generator := assets.NewGenerator(f.library, rt.GenerateVector, nil, nil)
			if tc.enabled {
				generator.WithDiagnosticLogger(log.New(&output, "", 0))
			}
			intent := assets.GenerationIntent{Brief: "private-brief", Constraints: assets.GenerationConstraints{
				Width: 16, Height: 16, AnchorNames: []string{"private-group"},
				Metadata: assets.Metadata{Name: "private-name", Role: "background"},
			}}
			got, err := generator.Generate(ctx, "", "", "test-svg", intent)
			if err != nil {
				t.Fatal(err)
			}
			if got.Outcome.State == "committed" {
				// A replay is not a second model attempt and must not log one.
				if _, err = generator.Generate(ctx, "", "", "test-svg", intent); err != nil {
					t.Fatal(err)
				}
			}
			line := output.String()
			if !tc.enabled {
				if line != "" {
					t.Fatalf("logged with diagnostics disabled: %q", line)
				}
				return
			}
			if strings.Count(line, "\n") != 1 || !strings.HasPrefix(line, "SVG_DIAG operation=test-svg attempt=1 ") {
				t.Fatalf("expected exactly one correlated summary: %q", line)
			}
			for _, token := range tc.want {
				if !strings.Contains(line, token) {
					t.Errorf("missing %q from %q", token, line)
				}
			}
			for _, elapsed := range []string{"total_ms=", "preflight_ms=", "admission_ms=", "run_ms=", "reconcile_ms=", "tool_ms=", "validation_ms=", "registration_ms="} {
				if !strings.Contains(line, elapsed) {
					t.Errorf("missing timing %q from %q", elapsed, line)
				}
			}
			if !strings.Contains(line, "steps=1:model:succeeded:") ||
				!strings.Contains(line, ",2:tool:") || !strings.Contains(line, ",3:model:succeeded:") {
				t.Errorf("missing ordered model and tool steps: %q", line)
			}
			firstUsage := "-"
			if tc.name == "saved" {
				firstUsage = "321"
			}
			wantOutput := regexp.MustCompile(` model_output=1:[0-9]+\.[0-9]{3}:` + firstUsage + `,2:[0-9]+\.[0-9]{3}:-\n$`)
			if !wantOutput.MatchString(line) {
				t.Errorf("missing per-invocation first output or correct usage: %q", line)
			}
			for _, secret := range []string{"private-", "#112233", tc.geometry} {
				if strings.Contains(line, secret) {
					t.Errorf("diagnostic leaked %q", secret)
				}
			}
		})
	}
}

func TestSVGOptOutModifiesOnlyItsProviderRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	f := newDiscoveryFixture(t, ctx)
	type observed struct {
		mode, path, brief string
	}
	seen := make(chan observed, 4)
	transport := vectorDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		var body struct {
			wireRequest
			Thinking struct{ Type string }
		}
		raw, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil || int64(len(raw)) != req.ContentLength {
			return nil, errors.New("incorrect provider body length")
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		seen <- observed{body.Thinking.Type, req.URL.Path, body.lastUserText()}
		reply := sseTextAnswer("Saved.")
		if !body.hasToolMessage() {
			reply = sseToolCallAnswer("draw", ToolGenerateAsset,
				`{"groups":[{"name":"room","shapes":[{"kind":"rect","color":"#112233","values":[0,0,8,8]}]}]}`)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(reply)),
		}, nil
	})
	rt, err := NewRuntime(ProviderConfig{
		BaseURL: "https://api.deepseek.com/v1", ModelRef: "deepseek-flash",
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil || !rt.SupportsSVGThinkingControl() {
		t.Fatalf("DeepSeek control unsupported: %v", err)
	}
	generator := assets.NewGenerator(f.library, rt.GenerateVector, nil, nil).WithThinkingControl(true)
	intent := assets.GenerationIntent{Brief: "画一个房间", Constraints: assets.GenerationConstraints{
		Width: 16, Height: 16, Metadata: assets.Metadata{Name: "Room", Role: "background"},
	}}
	for _, trial := range []struct {
		id, mode string
		off      bool
	}{{"disabled", "disabled", true}, {"default", "", false}} {
		intent.DisableThinking = trial.off
		status, err := generator.Generate(ctx, "", "", trial.id, intent)
		if err != nil || status.Outcome.State != "committed" {
			t.Fatalf("generation %s = %+v, %v", trial.id, status, err)
		}
		for range 2 {
			select {
			case call := <-seen:
				if call.path != "/v1/chat/completions" || call.mode != trial.mode ||
					!strings.Contains(call.brief, intent.Brief) || strings.Contains(call.brief, "disableThinking") {
					t.Errorf("unexpected request for %s: %+v", trial.id, call)
				}
			default:
				t.Fatal("model invocation missing")
			}
		}
	}
	intent.DisableThinking = false
	_, err = generator.Generate(ctx, "", "", "disabled", intent)
	var problem *assets.LibraryError
	if !errors.As(err, &problem) || problem.Code != "asset_operation_conflict" || len(seen) != 0 {
		t.Fatalf("changed opt-out must not replay or call model: %v", err)
	}
}
