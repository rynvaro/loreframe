package agent

import (
	"os"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/player"
)

// TestDialogueAdapterLive exercises the real provider path: the
// actual T05 player service through the T07 adapter against a
// configured model. It is opt-in and skipped by default; it
// requires LOREFRAME_LIVE_SMOKE=1, LLM_API_KEY and LLM_MODEL, the
// same gate as the T06 live smoke test. No provider key is
// available in this environment, so this test is recorded as
// untested in the PR description until a key is configured.
//
// The assertion is deliberately narrow: the reply is non-empty,
// and the outgoing trace contains the matched worldbook content,
// which is the state-aware proof. Reply wording is model output
// and is never asserted.
func TestDialogueAdapterLive(t *testing.T) {
	if os.Getenv("LOREFRAME_LIVE_SMOKE") != "1" {
		t.Skip("live provider test: set LOREFRAME_LIVE_SMOKE=1 with LLM_API_KEY and LLM_MODEL")
	}
	apiKey := os.Getenv("LLM_API_KEY")
	modelRef := os.Getenv("LLM_MODEL")
	if apiKey == "" || modelRef == "" {
		t.Skip("live provider test: LLM_API_KEY and LLM_MODEL are required")
	}
	rt, err := NewRuntime(ProviderConfig{
		BaseURL:    os.Getenv("LLM_BASE_URL"),
		ModelRef:   modelRef,
		APIKey:     apiKey,
		DebugTrace: true,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	s := newDialogueSetupLive(t, rt)
	started := s.start(t)
	sessionID := started.SessionID

	// Play the delivery so the worldbook predicate holds, then
	// ask about the parcel: the matched entry must reach the
	// model in the actual outgoing request.
	s.activate(t, sessionID, "act-1", "chat", "visit", 0)
	s.activate(t, sessionID, "act-2", "shop", "counter", 1)
	s.activate(t, sessionID, "act-3", "shop", "return", 2)
	res := s.send(t, sessionID, "msg-1", 3, "tell me about the parcel")
	if res.Reply.Text == "" {
		t.Fatal("live reply is empty")
	}
	if res.RunID == "" {
		t.Fatal("live result RunID is empty")
	}
	traces := rt.Traces().List(started.DialogueSessionID)
	if len(traces) == 0 {
		t.Fatal("no live trace was captured")
	}
	found := false
	for _, trace := range traces {
		if strings.Contains(string(trace.RequestBody), "rare book") {
			found = true
		}
	}
	if !found {
		t.Fatal("no live trace contains the matched worldbook content")
	}
}

// newDialogueSetupLive wires a player Service through the adapter
// over the given live Runtime, using the Quiet Bookshop fixture.
// The fake endpoint fixture is not used: rt is already built.
func newDialogueSetupLive(t *testing.T, rt *Runtime) *dialogueSetup {
	t.Helper()
	// Reuse the fake-endpoint setup builder for the fixture
	// definition and revision; only the Runtime and the service
	// built over it are replaced.
	s := newDialogueSetup(t, true, nil)
	adapter, err := NewDialogueAdapter(rt, s.reader)
	if err != nil {
		t.Fatalf("NewDialogueAdapter: %v", err)
	}
	svc, err := player.NewService(s.reader, player.Config{
		Dialogue: adapter,
		Catalog:  s.catalog,
		NewSessionID: func() (string, error) {
			return "play-1", nil
		},
	})
	if err != nil {
		t.Fatalf("player.NewService: %v", err)
	}
	s.svc = svc
	s.rt = rt
	return s
}
