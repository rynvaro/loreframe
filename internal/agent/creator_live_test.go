package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

// TestCreatorLiveSchemaDelivery is an explicit opt-in check, separate
// from the deterministic local verification suite. It runs one real
// creator Run against the configured provider and is skipped unless
// all of the following are set:
//
//	LOREFRAME_LIVE_SMOKE=1
//	LLM_API_KEY=<a real provider key>
//	LLM_MODEL=<a real model name>
//
// LLM_BASE_URL optionally overrides the default OpenAI endpoint.
// The test never runs in the default suite and never commits its
// output as evidence.
//
// The check is outcome-based, not trace-based: creator debug traces
// stay off with real credentials until T10 verifies safe redaction,
// so the test proves schema delivery by the model actually calling
// the tools — it asks the model to list the pages and then propose
// one exact title change, and asserts the saved proposal carries
// that title. A model that only answers, or proposes something else,
// fails the test with the actual outcome logged.
func TestCreatorLiveSchemaDelivery(t *testing.T) {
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
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("assets.Load = %v, want nil", err)
	}
	dbPath := filepath.Join(t.TempDir(), "creator-live.db")
	store, err := storage.Open(context.Background(), dbPath, storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("storage.Open = %v, want nil", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	works, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	w, rev, err := works.CreateWork(ctx, work.CreateWorkInput{
		RequestID:        "req-live-create",
		Title:            "The Quiet Bookshop",
		CharacterName:    "Mara",
		CharacterPersona: "A patient bookseller.",
		OpeningText:      "Welcome to the bookshop.",
	})
	if err != nil {
		t.Fatalf("CreateWork = %v, want nil", err)
	}
	svc, err := NewCreatorService(rt, works, store, cat)
	if err != nil {
		t.Fatalf("NewCreatorService = %v, want nil", err)
	}
	out, err := svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-live", WorkID: w.ID, BaseRevisionID: rev.ID,
		RequestID: "req-live-1",
		Input:     "List the pages of this work, then propose changing the work title to exactly 'The Quiet Bookshop (Revised)'.",
	})
	if err != nil {
		t.Fatalf("SendMessage = %v, want nil", err)
	}
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("Kind = %q (diagnostic %q, reply %q), want proposal_saved: the model did not use the creator tools as instructed", out.Kind, out.Diagnostic, out.Reply)
	}
	if out.Proposal.Candidate.Title != "The Quiet Bookshop (Revised)" {
		t.Fatalf("Candidate.Title = %q, want %q", out.Proposal.Candidate.Title, "The Quiet Bookshop (Revised)")
	}
	if out.Proposal.Status != work.ProposalPending {
		t.Fatalf("Proposal.Status = %q, want pending", out.Proposal.Status)
	}
	t.Logf("live creator proposal %s saved from run %s", out.Proposal.ID, out.Ref.RunID)
}
