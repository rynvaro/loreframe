package agent

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
)

// TestLiveProviderSmoke is an explicit opt-in check, separate from
// the deterministic local verification suite. It runs one real text
// Run against the configured provider and is skipped unless all of
// the following are set:
//
//	LOREFRAME_LIVE_SMOKE=1
//	LLM_API_KEY=<a real provider key>
//	LLM_MODEL=<a real model name>
//
// LLM_BASE_URL optionally overrides the default OpenAI endpoint.
// The test never runs in the default suite and never commits its
// output as evidence; a passing local suite says nothing about live
// provider compatibility.
func TestLiveProviderSmoke(t *testing.T) {
	if os.Getenv("LOREFRAME_LIVE_SMOKE") != "1" {
		t.Skip("live provider smoke is opt-in (LOREFRAME_LIVE_SMOKE=1)")
	}
	apiKey := os.Getenv("LLM_API_KEY")
	modelRef := os.Getenv("LLM_MODEL")
	if apiKey == "" || modelRef == "" {
		t.Skip("live provider smoke needs LLM_API_KEY and LLM_MODEL")
	}
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:  os.Getenv("LLM_BASE_URL"),
		ModelRef: modelRef,
		APIKey:   apiKey,
	})
	if err != nil {
		t.Fatalf("NewRuntime() = %v, want nil", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	handle, _, err := rt.StartCharacterRun(ctx, "s-live", "Reply with exactly: live ok", "You are a helpful assistant.", nil)
	if err != nil {
		t.Fatalf("StartCharacterRun() = %v, want nil", err)
	}
	result, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait() = %v, want nil", err)
	}
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("status = %s, failure = %+v, want completed", result.Status, result.Failure)
	}
	if result.Final == nil || result.Final.Text == "" {
		t.Fatalf("final = %+v, want a non-empty reply", result.Final)
	}
	t.Logf("live reply: %q (usage: %+v)", result.Final.Text, result.Usage)
}
