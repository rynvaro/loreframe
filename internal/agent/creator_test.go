package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/tool"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

// creatorTestEnv is one creator test setup: a fixture provider, a
// runtime, a file-backed work store with one created work, and the
// creator service under test.
type creatorTestEnv struct {
	fixture *fixtureServer
	rt      *Runtime
	store   *storage.Store
	works   *work.WorkService
	svc     *CreatorService
	workID  string
	baseRev *work.Revision
	dbPath  string
}

func testCreatorCatalog(t *testing.T) *assets.Catalog {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("assets.Load = %v, want nil", err)
	}
	return cat
}

func newCreatorTestEnv(t *testing.T) *creatorTestEnv {
	t.Helper()
	return newCreatorTestEnvWithFixture(t, newFixtureServer(t))
}

func newCreatorTestEnvWithFixture(t *testing.T, fixture *fixtureServer) *creatorTestEnv {
	t.Helper()
	rt := testRuntime(t, fixture, false)
	cat := testCreatorCatalog(t)
	dbPath := filepath.Join(t.TempDir(), "creator.db")
	store, err := storage.Open(context.Background(), dbPath, storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("storage.Open = %v, want nil", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	works, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	w, rev, err := works.CreateWork(ctx, work.CreateWorkInput{
		RequestID:        "req-create-1",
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
	return &creatorTestEnv{
		fixture: fixture, rt: rt, store: store, works: works, svc: svc,
		workID: w.ID, baseRev: rev, dbPath: dbPath,
	}
}

// reopen simulates a process restart: the store is closed and
// reopened on the same database file with a fresh runtime and
// service, while the fixture provider (and its request count) is
// shared, so a replay that makes a model call is observable.
func (e *creatorTestEnv) reopen(t *testing.T) *creatorTestEnv {
	t.Helper()
	if err := e.store.Close(); err != nil {
		t.Fatalf("store.Close = %v, want nil", err)
	}
	cat := testCreatorCatalog(t)
	store, err := storage.Open(context.Background(), e.dbPath, storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("storage.Open = %v, want nil", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rt := testRuntime(t, e.fixture, false)
	works, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	svc, err := NewCreatorService(rt, works, store, cat)
	if err != nil {
		t.Fatalf("NewCreatorService = %v, want nil", err)
	}
	return &creatorTestEnv{
		fixture: e.fixture, rt: rt, store: store, works: works, svc: svc,
		workID: e.workID, baseRev: e.baseRev, dbPath: e.dbPath,
	}
}

// requestHash returns the creator request fingerprint for the env's
// work and base revision with the given input and no selection.
func (e *creatorTestEnv) requestHash(t *testing.T, input string) string {
	t.Helper()
	hash, err := work.CreatorProposalFingerprint(e.workID, e.baseRev.ID, input, nil)
	if err != nil {
		t.Fatalf("CreatorProposalFingerprint = %v, want nil", err)
	}
	return hash
}

func (e *creatorTestEnv) send(t *testing.T, sessionID, requestID, input string) *CreatorOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	out, err := e.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: sessionID, WorkID: e.workID, BaseRevisionID: e.baseRev.ID,
		RequestID: requestID, Input: input,
	})
	if err != nil {
		t.Fatalf("SendMessage(%q) = %v, want nil", input, err)
	}
	return out
}

func (e *creatorTestEnv) sendErr(t *testing.T, sessionID, requestID, input string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, err := e.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: sessionID, WorkID: e.workID, BaseRevisionID: e.baseRev.ID,
		RequestID: requestID, Input: input,
	})
	return err
}

// wireToolNames returns the tool names of the nth recorded provider
// request.
func (e *creatorTestEnv) wireToolNames(t *testing.T, n int) []string {
	t.Helper()
	body := e.fixture.body(n)
	if body == nil {
		t.Fatalf("no provider request %d was recorded", n)
	}
	var req wireRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("recorded request %d is not JSON: %v", n, err)
	}
	names := make([]string, 0, len(req.Tools))
	for _, def := range req.Tools {
		names = append(names, def.Function.Name)
	}
	return names
}

// TestCreatorRegistryOnlyReadAndProposeTools verifies the creator registers
// exactly the four scoped tools: no apply, approve or commit tool
// exists, so the creator cannot directly approve or commit.
func TestCreatorRegistryOnlyReadAndProposeTools(t *testing.T) {
	env := newCreatorTestEnv(t)
	defs := creatorToolDefinitions()
	if len(defs) != 4 {
		t.Fatalf("len(definitions) = %d, want 4", len(defs))
	}
	names := make(map[string]bool, len(defs))
	for _, def := range defs {
		names[def.Name] = true
	}
	for _, want := range creatorToolNames {
		if !names[want] {
			t.Errorf("tool %q is missing from the registry", want)
		}
	}
	for _, forbidden := range []string{"apply_changes", "approve", "commit", "apply_proposal", "generate_asset"} {
		if names[forbidden] {
			t.Errorf("tool %q must not exist", forbidden)
		}
	}
	// The schemas must register: a registry built from them holds
	// exactly the three definitions.
	registry, err := creatorRegistry(newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t)))
	if err != nil {
		t.Fatalf("creatorRegistry = %v, want nil", err)
	}
	if registry == nil {
		t.Fatal("creatorRegistry returned nil")
	}
}

// TestCreatorProposeSavesProposal verifies the happy path: a propose
// Run persists the exact validated candidate as a pending proposal,
// the base revision is unchanged, and the provider request carries
// exactly the four tool definitions.
func TestCreatorProposeSavesProposal(t *testing.T) {
	env := newCreatorTestEnv(t)
	before, err := json.Marshal(env.baseRev.Definition)
	if err != nil {
		t.Fatalf("marshal base = %v", err)
	}
	out := env.send(t, "sess-propose", "req-propose-1", "creator propose")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("Kind = %q, want proposal_saved (diagnostic %q)", out.Kind, out.Diagnostic)
	}
	if out.RunStatus != domain.RunStatusCompleted {
		t.Fatalf("RunStatus = %s, want completed", out.RunStatus)
	}
	if out.Reply != "Proposed." {
		t.Fatalf("Reply = %q, want %q", out.Reply, "Proposed.")
	}
	prop := out.Proposal
	if prop == nil {
		t.Fatal("Proposal is nil")
	}
	if prop.Status != work.ProposalPending {
		t.Fatalf("Proposal.Status = %q, want pending", prop.Status)
	}
	if prop.Candidate.Title != "New Title" {
		t.Fatalf("Candidate.Title = %q, want %q", prop.Candidate.Title, "New Title")
	}
	if len(prop.Operations) != 1 || prop.Operations[0].Op != work.OpSetTitle {
		t.Fatalf("Operations = %+v, want one set_title", prop.Operations)
	}
	if prop.BaseRevisionID != env.baseRev.ID || prop.WorkID != env.workID {
		t.Fatalf("proposal base = %s/%s, want %s/%s", prop.WorkID, prop.BaseRevisionID, env.workID, env.baseRev.ID)
	}
	if prop.RequestID != "req-propose-1" || prop.SourceSessionID != "sess-propose" || prop.SourceRunID != out.Ref.RunID {
		t.Fatalf("proposal origin = %s/%s/%s, want sess-propose/%s/req-propose-1", prop.SourceSessionID, prop.SourceRunID, prop.RequestID, out.Ref.RunID)
	}
	// The persisted proposal reads back identically.
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	stored, err := env.works.Proposal(ctx, prop.ID)
	if err != nil {
		t.Fatalf("Proposal(%s) = %v, want nil", prop.ID, err)
	}
	if stored.Candidate.Title != "New Title" {
		t.Fatalf("stored Candidate.Title = %q, want %q", stored.Candidate.Title, "New Title")
	}
	// The base revision is unchanged by the propose Run.
	rev, err := env.works.Revision(ctx, env.workID, env.baseRev.ID)
	if err != nil {
		t.Fatalf("Revision = %v, want nil", err)
	}
	after, err := json.Marshal(rev.Definition)
	if err != nil {
		t.Fatalf("marshal base = %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("base revision changed during a propose Run")
	}
	// The provider request carries exactly the four creator tools.
	if got := env.wireToolNames(t, 0); len(got) != 4 || got[0] != ToolListResources || got[1] != ToolReadResource || got[2] != ToolProposeChanges || got[3] != ToolSearchAssets {
		t.Fatalf("wire tools = %v, want [list_resources read_resource propose_changes search_assets]", got)
	}
}

// TestCreatorListAndRead verifies list_resources and read_resource
// execute against the pinned base and their results reach the model.
func TestCreatorListAndRead(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-list", "req-list-1", "creator list")
	if out.Kind != CreatorOutcomeAnswer {
		t.Fatalf("Kind = %q, want answer", out.Kind)
	}
	if out.Reply != "Listed pages." {
		t.Fatalf("Reply = %q, want %q", out.Reply, "Listed pages.")
	}
	if out.Proposal != nil {
		t.Fatal("Proposal is set for an answer-only Run")
	}
	// The list result on the wire names the chat page.
	req := env.fixture.lastWireRequest(t)
	found := false
	for _, m := range req.Messages {
		if m.Role == "tool" && strings.Contains(m.Content, `"id":"chat"`) {
			found = true
		}
	}
	if !found {
		t.Fatal("no wire tool result lists the chat page")
	}

	env2 := newCreatorTestEnv(t)
	out = env2.send(t, "sess-read", "req-read-1", "creator read")
	if out.Kind != CreatorOutcomeAnswer || out.Reply != "Read it." {
		t.Fatalf("Kind/Reply = %q/%q, want answer/\"Read it.\"", out.Kind, out.Reply)
	}
}

// TestCreatorEnricherReachesWire verifies the host-data block
// (capability data, base identity) reaches the provider request on
// the first user message, appended after the admitted input.
func TestCreatorEnricherReachesWire(t *testing.T) {
	env := newCreatorTestEnv(t)
	env.send(t, "sess-enrich", "req-enrich-1", "creator list")
	req := env.fixture.lastWireRequest(t)
	var firstUser string
	for _, m := range req.Messages {
		if m.Role == "user" {
			firstUser = m.Content
			break
		}
	}
	if !strings.HasPrefix(firstUser, "creator list\n\n[Host data") {
		t.Fatalf("first user message = %q, want the admitted input plus the host-data block", firstUser)
	}
	if !strings.Contains(firstUser, env.baseRev.ID) {
		t.Fatal("first user message does not name the base revision")
	}
	if !strings.Contains(firstUser, `"layouts"`) {
		t.Fatal("first user message does not carry the capability data")
	}
}

// TestCreatorInvalidThenFix verifies an invalid proposal attempt is
// rejected with a PublicError the model can correct, and the
// corrected attempt is the one persisted: the last attempt wins.
func TestCreatorInvalidThenFix(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-fix", "req-fix-1", "creator propose invalid then fix")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("Kind = %q, want proposal_saved (diagnostic %q)", out.Kind, out.Diagnostic)
	}
	if out.Proposal.Candidate.Title != "Fixed Title" {
		t.Fatalf("Candidate.Title = %q, want %q", out.Proposal.Candidate.Title, "Fixed Title")
	}
	// The transcript shows the first attempt failed with a
	// PublicError (tool_error) and the last attempt succeeded.
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	snap, err := env.rt.GetRun(ctx, out.Ref)
	if err != nil {
		t.Fatalf("GetRun = %v, want nil", err)
	}
	_, result, found := lastProposeAttempt(snap.Transcript)
	if !found || result == nil || result.Failure != nil {
		t.Fatal("last propose attempt did not succeed; want the corrected attempt to win")
	}
	// The first propose attempt's result must be a PublicError
	// rejection, not a schema rejection: the executor ran.
	failed := 0
	succeeded := 0
	for i := range snap.Transcript {
		if snap.Transcript[i].Role == domain.MessageRoleTool && snap.Transcript[i].ToolResult != nil {
			if snap.Transcript[i].ToolResult.Failure != nil {
				failed++
				if snap.Transcript[i].ToolResult.Failure.Code != domain.ErrorTool {
					t.Errorf("failed attempt code = %s, want tool_error", snap.Transcript[i].ToolResult.Failure.Code)
				}
				if !strings.Contains(snap.Transcript[i].ToolResult.Failure.Message, "proposal rejected") {
					t.Errorf("failed attempt message = %q, want a proposal rejection", snap.Transcript[i].ToolResult.Failure.Message)
				}
			} else {
				succeeded++
			}
		}
	}
	if failed != 1 || succeeded != 1 {
		t.Fatalf("tool results: %d failed, %d succeeded; want 1 and 1", failed, succeeded)
	}
}

// TestCreatorBadSchemaThenFix verifies a schema-invalid propose call
// is rejected before executor entry (tool_rejected) and the corrected
// batch is the one persisted.
func TestCreatorBadSchemaThenFix(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-schema", "req-schema-1", "creator propose bad schema")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("Kind = %q, want proposal_saved (diagnostic %q)", out.Kind, out.Diagnostic)
	}
	if out.Proposal.Candidate.Title != "Schema Fixed" {
		t.Fatalf("Candidate.Title = %q, want %q", out.Proposal.Candidate.Title, "Schema Fixed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	snap, err := env.rt.GetRun(ctx, out.Ref)
	if err != nil {
		t.Fatalf("GetRun = %v, want nil", err)
	}
	proposeCalls := 0
	rejected := 0
	for i := range snap.Transcript {
		msg := &snap.Transcript[i]
		if msg.Role == domain.MessageRoleAssistant {
			for j := range msg.ToolCalls {
				if msg.ToolCalls[j].Name == ToolProposeChanges {
					proposeCalls++
				}
			}
		}
		if msg.Role == domain.MessageRoleTool && msg.ToolResult != nil && msg.ToolResult.Failure != nil {
			if msg.ToolResult.Failure.Code == domain.ErrorToolRejected {
				rejected++
			}
		}
	}
	if proposeCalls != 2 {
		t.Fatalf("propose_changes calls = %d, want 2", proposeCalls)
	}
	if rejected != 1 {
		t.Fatalf("tool_rejected results = %d, want 1 (the schema-invalid attempt never entered the executor)", rejected)
	}
}

func TestCreatorCorrectsMissingCharacterID(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-missing-id", "req-missing-id", "creator add character with missing id")
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatalf("outcome = %q, want a saved pending proposal", out.Kind)
	}
	if got := out.Proposal.Candidate.Characters["brook"]; got.Name != "Brook" || got.Persona != "A bookseller." {
		t.Fatalf("candidate character = %+v, want Brook the bookseller", got)
	}
	if _, found := env.baseRev.Definition.Characters["brook"]; found {
		t.Fatal("proposal changed the pinned base")
	}
	var req wireRequest
	if err := json.Unmarshal(env.fixture.body(0), &req); err != nil {
		t.Fatal(err)
	}
	for _, tool := range req.Tools {
		if tool.Function.Name == ToolProposeChanges {
			var schema struct {
				Properties struct {
					Operations struct {
						Description string `json:"description"`
					} `json:"operations"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(tool.Function.Parameters, &schema); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(schema.Properties.Operations.Description, `"op":"upsert_character","id":"brook"`) {
				t.Fatal("provider did not receive a character operation example with a top-level ID")
			}
			return
		}
	}
	t.Fatal("propose_changes tool missing from provider request")
}

// TestCreatorNoProposal verifies a Run that never proposes returns
// an answer outcome and persists nothing.
func TestCreatorNoProposal(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-noprop", "req-noprop-1", "creator no proposal")
	if out.Kind != CreatorOutcomeAnswer {
		t.Fatalf("Kind = %q, want answer", out.Kind)
	}
	if out.Reply != "Just chatting." {
		t.Fatalf("Reply = %q, want %q", out.Reply, "Just chatting.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := env.store.ProposalByRequest(ctx, "sess-noprop", "req-noprop-1", env.requestHash(t, "creator no proposal")); !isProposalNotFound(err) {
		t.Fatalf("ProposalByRequest = %v, want proposal_not_found", err)
	}
}

// TestCreatorFailedRun verifies a Run that fails after staging a
// candidate persists nothing: staged data is discarded.
func TestCreatorFailedRun(t *testing.T) {
	env := newCreatorTestEnv(t)
	err := env.sendErr(t, "sess-fail", "req-fail-1", "creator propose then break")
	if !isCreatorError(err, "model_failed") {
		t.Fatalf("SendMessage = %v, want creator model_failed", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := env.store.ProposalByRequest(ctx, "sess-fail", "req-fail-1", env.requestHash(t, "creator propose then break")); !isProposalNotFound(err) {
		t.Fatalf("ProposalByRequest = %v, want proposal_not_found", err)
	}
	proposals, _, err := env.works.ListProposals(ctx, env.workID, "", 10, "")
	if err != nil {
		t.Fatalf("ListProposals = %v, want nil", err)
	}
	if len(proposals) != 0 {
		t.Fatalf("proposals = %d, want 0 after a failed Run", len(proposals))
	}
}

// TestCreatorProviderFailure verifies a provider transport failure
// is a model failure and persists nothing.
func TestCreatorProviderFailure(t *testing.T) {
	env := newCreatorTestEnv(t)
	env.fixture.failStatus = 500
	defer func() { env.fixture.failStatus = 0 }()
	err := env.sendErr(t, "sess-prov", "req-prov-1", "creator propose")
	if !isCreatorError(err, "model_failed") {
		t.Fatalf("SendMessage = %v, want creator model_failed", err)
	}
}

// TestCreatorRepeatCallIDs verifies repeated tool call IDs across
// invocations correlate by (ModelStepID, CallID): the second batch
// wins and is the one persisted.
func TestCreatorRepeatCallIDs(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-repeat", "req-repeat-1", "creator repeat ids")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("Kind = %q, want proposal_saved (diagnostic %q)", out.Kind, out.Diagnostic)
	}
	if out.Proposal.Candidate.Title != "Second" {
		t.Fatalf("Candidate.Title = %q, want %q (the second batch wins)", out.Proposal.Candidate.Title, "Second")
	}
}

// TestCreatorDurableReplayAfterRestart verifies an identical retry
// after a restart replays the saved proposal from the store: same
// proposal ID, same original Run identity, no new model call, and
// the original Run's reply is not retained.
func TestCreatorDurableReplayAfterRestart(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-replay", "req-replay-1", "creator propose")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("first Kind = %q, want proposal_saved", out.Kind)
	}
	before := env.fixture.count()
	reopened := env.reopen(t)
	replayed := reopened.send(t, "sess-replay", "req-replay-1", "creator propose")
	if replayed.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("replay Kind = %q, want proposal_saved", replayed.Kind)
	}
	if replayed.Proposal.ID != out.Proposal.ID {
		t.Fatalf("replay proposal = %s, want %s", replayed.Proposal.ID, out.Proposal.ID)
	}
	if replayed.Ref != out.Ref {
		t.Fatalf("replay RunRef = %+v, want %+v (the original Run identity)", replayed.Ref, out.Ref)
	}
	if replayed.Reply != "" {
		t.Fatalf("replay Reply = %q, want empty (the original Run text is not retained)", replayed.Reply)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests after replay = %d, want %d (no model call on replay)", got, before)
	}
}

// TestCreatorChangedInputConflicts verifies a reused request ID with
// changed input or selection conflicts with the durable record.
func TestCreatorChangedInputConflicts(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-conflict", "req-conflict-1", "creator propose")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("first Kind = %q, want proposal_saved", out.Kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	// The durable check runs before any Run is admitted, so the
	// changed input must conflict without a new provider request.
	before := env.fixture.count()
	_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-conflict", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-conflict-1", Input: "creator list",
	})
	if !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("changed input SendMessage = %v, want creator idempotency_conflict", err)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests after conflict = %d, want %d (no Run admitted)", got, before)
	}
	// Changed selection, same request identity.
	_, err = env.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-conflict", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-conflict-1", Input: "creator propose",
		Selection: &work.CreatorSelection{Kind: "page", ID: "chat"},
	})
	if !isCreatorError(err, "idempotency_conflict") {
		t.Fatalf("changed selection SendMessage = %v, want creator idempotency_conflict", err)
	}
}

// TestCreatorOversizedInput verifies an over-limit creator input is
// rejected before any Run is admitted.
func TestCreatorOversizedInput(t *testing.T) {
	env := newCreatorTestEnv(t)
	before := env.fixture.count()
	input := strings.Repeat("x", work.MaxCreatorInputBytes+1)
	err := env.sendErr(t, "sess-big", "req-big-1", input)
	if !isCreatorError(err, "invalid_input") {
		t.Fatalf("SendMessage = %v, want creator invalid_input", err)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests = %d, want %d (no Run admitted)", got, before)
	}
}

// TestCreatorOversizedCandidate verifies a candidate over the work
// byte bound is rejected by the executor with a PublicError and
// nothing is staged.
func TestCreatorOversizedCandidate(t *testing.T) {
	env := newCreatorTestEnv(t)
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	executor := proposeChangesExecutor{staging: staging}
	title := strings.Repeat("x", work.MaxWorkBytes)
	args, err := json.Marshal(map[string]any{
		"operations": []map[string]any{{"op": "set_title", "title": title}},
	})
	if err != nil {
		t.Fatalf("marshal args = %v", err)
	}
	_, err = executor.Execute(context.Background(), domain.ToolCall{
		ID: "call-big", Name: ToolProposeChanges, Arguments: string(args),
	})
	var pe *tool.PublicError
	if !errors.As(err, &pe) {
		t.Fatalf("Execute = %v, want a PublicError", err)
	}
	if !strings.Contains(pe.Message, "candidate_too_large") {
		t.Fatalf("PublicError = %q, want candidate_too_large", pe.Message)
	}
	if staging.staged() != nil {
		t.Fatal("staged candidate is set after a rejected attempt")
	}
}

// TestCreatorOversizedList verifies list_resources caps its entries
// explicitly: total is complete and truncated is set.
func TestCreatorOversizedList(t *testing.T) {
	cat := testCreatorCatalog(t)
	base := &work.WorkDefinition{
		SchemaVersion: work.CurrentSchemaVersion,
		Title:         "Many Pages",
		Pages:         map[string]work.Page{},
	}
	for i := 0; i < MaxCreatorListResults+10; i++ {
		id := "page-" + strings.Repeat("a", 10) + "-" + string(rune('a'+i%26)) + string(rune('0'+i%10))
		base.Pages[id] = work.Page{Title: "Page", Layout: work.Layout{Kind: work.LayoutChat, CharacterID: "c"}}
	}
	staging := newCreatorStaging(base, cat)
	executor := listResourcesExecutor{staging: staging}
	out, err := executor.Execute(context.Background(), domain.ToolCall{
		ID: "call-list", Name: ToolListResources, Arguments: `{"kind":"page"}`,
	})
	if err != nil {
		t.Fatalf("Execute = %v, want nil", err)
	}
	var result creatorListResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("unmarshal result = %v", err)
	}
	if len(result.Resources) != MaxCreatorListResults {
		t.Fatalf("resources = %d, want %d", len(result.Resources), MaxCreatorListResults)
	}
	if result.Total != MaxCreatorListResults+10 {
		t.Fatalf("total = %d, want %d", result.Total, MaxCreatorListResults+10)
	}
	if !result.Truncated {
		t.Fatal("truncated = false, want true")
	}
}

// TestCreatorReadNotFound verifies a missing resource is a
// PublicError the model can correct, not an executor failure.
func TestCreatorReadNotFound(t *testing.T) {
	env := newCreatorTestEnv(t)
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	executor := readResourceExecutor{staging: staging}
	_, err := executor.Execute(context.Background(), domain.ToolCall{
		ID: "call-read", Name: ToolReadResource, Arguments: `{"kind":"page","id":"missing"}`,
	})
	var pe *tool.PublicError
	if !errors.As(err, &pe) {
		t.Fatalf("Execute = %v, want a PublicError", err)
	}
	if !strings.Contains(pe.Message, "resource not found") {
		t.Fatalf("PublicError = %q, want resource not found", pe.Message)
	}
}

// TestCreatorFinalizeNonterminal verifies a snapshot that is not
// terminal cannot be finalized: the outcome is unavailable.
func TestCreatorFinalizeNonterminal(t *testing.T) {
	env := newCreatorTestEnv(t)
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, err := env.svc.finalize(ctx, CreatorMessageRequest{
		SessionID: "sess-nonterm", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-nonterm-1", Input: "creator propose",
	}, domain.RunSnapshot{Ref: domain.RunRef{SessionID: "sess-nonterm", RunID: "run-x"}, Status: domain.RunStatusRunning}, staging, nil)
	if !isCreatorError(err, "outcome_unavailable") {
		t.Fatalf("finalize(running) = %v, want creator outcome_unavailable", err)
	}
}

// TestCreatorDurableSaveError verifies a durable save failure after
// a successful propose attempt surfaces as storage_failed, persists
// nothing, and never triggers an automatic model retry.
func TestCreatorDurableSaveError(t *testing.T) {
	env := newCreatorTestEnv(t)
	cat := testCreatorCatalog(t)
	works, err := work.NewWorkService(failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	svc, err := NewCreatorService(env.rt, works, failingSaveRepository{env.store}, cat)
	if err != nil {
		t.Fatalf("NewCreatorService = %v, want nil", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, err = svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-savefail", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-savefail-1", Input: "creator propose",
	})
	if !isCreatorError(err, "storage_failed") {
		t.Fatalf("SendMessage = %v, want creator storage_failed", err)
	}
	// Exactly one Run happened: the failed save did not retry the model.
	if got := env.fixture.count(); got != 2 {
		t.Fatalf("provider requests = %d, want 2 (one Run, no retry)", got)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), testTimeout)
	defer cancel2()
	proposals, _, err := env.works.ListProposals(ctx2, env.workID, "", 10, "")
	if err != nil {
		t.Fatalf("ListProposals = %v, want nil", err)
	}
	if len(proposals) != 0 {
		t.Fatalf("proposals = %d, want 0 after a failed save", len(proposals))
	}
}

// failingSaveRepository delegates to a real repository except
// SaveProposal, which always fails: it proves a durable save failure
// surfaces without a model retry.
type failingSaveRepository struct {
	work.Repository
}

func (f failingSaveRepository) SaveProposal(ctx context.Context, in work.SaveProposalRequest) (*work.Proposal, error) {
	return nil, work.NewRepositoryError(work.CodeStorageFailed, "storage failed")
}

// TestCreatorSessionBusy verifies a second message on a session with
// an active Run is rejected without disturbing the active Run.
func TestCreatorSessionBusy(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
			SessionID: "sess-busy", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-busy-1", Input: "creator block",
		})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if env.fixture.count() == 0 {
		cancel()
		t.Fatal("provider request never started")
	}
	err := env.sendErr(t, "sess-busy", "req-busy-2", "creator propose")
	if !isCreatorError(err, "session_busy") {
		t.Fatalf("second SendMessage = %v, want creator session_busy", err)
	}
	cancel()
	select {
	case err := <-done:
		// Cancelling the wait cancels the Run explicitly and
		// drains for its terminal snapshot, so the outcome is
		// the confirmed Cancelled failure (model_failed), not
		// outcome_unavailable. Nothing must be persisted
		// either way.
		if !isCreatorError(err, "model_failed") {
			t.Fatalf("blocked SendMessage = %v, want creator model_failed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked SendMessage did not return after cancel")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), testTimeout)
	defer cancel2()
	if _, err := env.store.ProposalByRequest(ctx2, "sess-busy", "req-busy-1", env.requestHash(t, "creator block")); !isProposalNotFound(err) {
		t.Fatalf("ProposalByRequest = %v, want proposal_not_found", err)
	}
}

// TestCreatorNewServiceValidation verifies the constructor rejects
// nil dependencies.
func TestCreatorNewServiceValidation(t *testing.T) {
	env := newCreatorTestEnv(t)
	cat := testCreatorCatalog(t)
	for _, tc := range []struct {
		name string
		rt   *Runtime
		ws   *work.WorkService
		repo work.Repository
		cat  *assets.Catalog
	}{
		{"nil runtime", nil, env.works, env.store, cat},
		{"nil works", env.rt, nil, env.store, cat},
		{"nil repo", env.rt, env.works, nil, cat},
		{"nil catalog", env.rt, env.works, env.store, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewCreatorService(tc.rt, tc.ws, tc.repo, tc.cat); err == nil {
				t.Fatal("NewCreatorService = nil, want an error")
			}
		})
	}
}

// newCreatorTestEnvTraced builds a creator test env whose runtime was
// built with DebugTrace enabled.
func newCreatorTestEnvTraced(t *testing.T) *creatorTestEnv {
	t.Helper()
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, true)
	cat := testCreatorCatalog(t)
	dbPath := filepath.Join(t.TempDir(), "creator.db")
	store, err := storage.Open(context.Background(), dbPath, storage.WithCatalog(cat))
	if err != nil {
		t.Fatalf("storage.Open = %v, want nil", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	works, err := work.NewWorkService(store, cat)
	if err != nil {
		t.Fatalf("NewWorkService = %v, want nil", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	w, rev, err := works.CreateWork(ctx, work.CreateWorkInput{
		RequestID:        "req-create-1",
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
	return &creatorTestEnv{
		fixture: fixture, rt: rt, store: store, works: works, svc: svc,
		workID: w.ID, baseRev: rev, dbPath: dbPath,
	}
}

// --- Review fixes (PR #37, maintainer review 2026-12-05) ---

// TestCreatorStaleBaseRejected verifies a creator message naming a
// base that is no longer the current saved head is rejected before
// any Run is admitted: no model call, stale_revision.
func TestCreatorStaleBaseRejected(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := env.works.SaveManual(ctx, work.SaveManualInput{
		WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Advanced"}},
		RequestID:  "req-advance-1",
	}); err != nil {
		t.Fatalf("SaveManual = %v, want nil", err)
	}
	before := env.fixture.count()
	err := env.sendErr(t, "sess-stale", "req-stale-1", "creator propose")
	if !isCreatorError(err, "stale_revision") {
		t.Fatalf("SendMessage = %v, want creator stale_revision", err)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests = %d, want %d (no Run admitted)", got, before)
	}
}

// TestCreatorDurableReplayAfterHeadAdvances verifies the durable
// replay stays first: an identical retry after the head advances
// replays the saved proposal with its original Run identity and
// makes no model call, instead of being rejected as stale.
func TestCreatorDurableReplayAfterHeadAdvances(t *testing.T) {
	env := newCreatorTestEnv(t)
	out := env.send(t, "sess-replay-head", "req-replay-head-1", "creator propose")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("first Kind = %q, want proposal_saved", out.Kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := env.works.SaveManual(ctx, work.SaveManualInput{
		WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		Operations: []work.Operation{{Op: work.OpSetTitle, Title: "Advanced"}},
		RequestID:  "req-advance-2",
	}); err != nil {
		t.Fatalf("SaveManual = %v, want nil", err)
	}
	before := env.fixture.count()
	replayed := env.send(t, "sess-replay-head", "req-replay-head-1", "creator propose")
	if replayed.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("replay Kind = %q, want proposal_saved", replayed.Kind)
	}
	if replayed.Proposal.ID != out.Proposal.ID {
		t.Fatalf("replay proposal = %s, want %s", replayed.Proposal.ID, out.Proposal.ID)
	}
	if replayed.Ref != out.Ref {
		t.Fatalf("replay RunRef = %+v, want %+v (the original Run identity)", replayed.Ref, out.Ref)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests after replay = %d, want %d (no model call on replay)", got, before)
	}
}

// TestCreatorMalformedSelectionRejected verifies incomplete or
// mismatched selections are rejected before any Run is admitted:
// an empty selection, a kind without an id, an element without its
// parent page, a parent page on a non-element kind, an element on
// the wrong page and a nonexistent resource.
func TestCreatorMalformedSelectionRejected(t *testing.T) {
	env := newCreatorTestEnv(t)
	cases := []struct {
		name string
		sel  *work.CreatorSelection
	}{
		{"empty selection", &work.CreatorSelection{}},
		{"kind without id", &work.CreatorSelection{Kind: "page"}},
		{"element without parent", &work.CreatorSelection{Kind: "element", ID: "visit"}},
		{"non-element with parent", &work.CreatorSelection{Kind: "page", ID: "chat", ParentPageID: "chat"}},
		{"element on wrong page", &work.CreatorSelection{Kind: "element", ID: "visit", ParentPageID: "shop"}},
		{"nonexistent resource", &work.CreatorSelection{Kind: "page", ID: "nope"}},
		{"invalid id", &work.CreatorSelection{Kind: "page", ID: "bad id!"}},
		{"unknown kind", &work.CreatorSelection{Kind: "scene", ID: "chat"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			before := env.fixture.count()
			_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
				SessionID: "sess-sel", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
				RequestID: "req-sel-" + strings.ReplaceAll(tc.name, " ", "-"), Input: "creator list",
				Selection: tc.sel,
			})
			if !isCreatorError(err, "invalid_input") {
				t.Fatalf("SendMessage = %v, want creator invalid_input", err)
			}
			if got := env.fixture.count(); got != before {
				t.Fatalf("provider requests = %d, want %d (no Run admitted)", got, before)
			}
		})
	}
}

// TestCreatorValidSelectionAdmitted verifies a selection that names
// a real resource of the pinned base is admitted: a page selection
// and an element selection on its owning page both run.
func TestCreatorValidSelectionAdmitted(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-validsel", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-validsel-1", Input: "creator list",
		Selection: &work.CreatorSelection{Kind: "page", ID: "chat"},
	})
	if err != nil {
		t.Fatalf("page selection SendMessage = %v, want nil", err)
	}

	// Add an element to the chat page, then select it on its
	// owning page. The new head is the base for the second send.
	rev, err := env.works.SaveManual(ctx, work.SaveManualInput{
		WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		Operations: []work.Operation{{
			Op: work.OpUpsertElement, PageID: "chat",
			Element: &work.Element{ID: "note", Kind: work.ElementText, Text: "A note."},
		}},
		RequestID: "req-add-element-1",
	})
	if err != nil {
		t.Fatalf("SaveManual = %v, want nil", err)
	}
	_, err = env.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-validsel", WorkID: env.workID, BaseRevisionID: rev.ID,
		RequestID: "req-validsel-2", Input: "creator list",
		Selection: &work.CreatorSelection{Kind: "element", ID: "note", ParentPageID: "chat"},
	})
	if err != nil {
		t.Fatalf("element selection SendMessage = %v, want nil", err)
	}
}

// TestCreatorCancelledAdmission verifies a caller context that
// already ended returns its own error before any admission: no Run
// is started, no store write happens, and the error is the
// cancellation, not a misleading storage failure.
func TestCreatorCancelledAdmission(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := env.fixture.count()
	_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
		SessionID: "sess-cancel", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-cancel-1", Input: "creator propose",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SendMessage = %v, want context.Canceled", err)
	}
	if got := env.fixture.count(); got != before {
		t.Fatalf("provider requests = %d, want %d (no Run admitted)", got, before)
	}
}

// TestVerifyTerminalPublication verifies the Session-authority check
// for terminal reconciliation: exact ref, released reservation and
// the publication the Run's status requires. Inconsistent stored
// state is outcome_unavailable with the exact ref, never a confirmed
// outcome.
func TestVerifyTerminalPublication(t *testing.T) {
	ref := domain.RunRef{SessionID: "s1", RunID: "r1"}
	finalMsg := domain.Message{ID: "m-final", RunID: "r1", Role: domain.MessageRoleAssistant, Text: "Done."}
	inputMsg := domain.Message{ID: "m-in", RunID: "r1", Role: domain.MessageRoleUser, Text: "hi"}
	completed := domain.RunSnapshot{
		Ref: ref, Status: domain.RunStatusCompleted, FinalMessageID: "m-final",
		Transcript: []domain.Message{inputMsg, finalMsg},
	}
	published := domain.SessionSnapshot{ID: "s1", History: []domain.Message{inputMsg, finalMsg}}
	failed := domain.RunSnapshot{
		Ref: ref, Status: domain.RunStatusFailed,
		Failure:    &domain.RunError{Code: domain.ErrorModel, Message: "model invocation failed"},
		Transcript: []domain.Message{inputMsg},
	}
	cancelled := domain.RunSnapshot{
		Ref: ref, Status: domain.RunStatusCancelled,
		Failure:    &domain.RunError{Code: domain.ErrorCancelled, Message: "run cancelled"},
		Transcript: []domain.Message{inputMsg},
	}
	empty := domain.SessionSnapshot{ID: "s1"}
	cases := []struct {
		name    string
		snap    domain.RunSnapshot
		session domain.SessionSnapshot
		wantOK  bool
	}{
		{"completed published", completed, published, true},
		{"nonterminal run", domain.RunSnapshot{Ref: ref, Status: domain.RunStatusRunning}, published, false},
		{"reservation held", completed, domain.SessionSnapshot{ID: "s1", ActiveRunID: "r1", History: published.History}, false},
		{"wrong run ref", domain.RunSnapshot{Ref: domain.RunRef{SessionID: "s1", RunID: "r2"}, Status: domain.RunStatusCompleted, FinalMessageID: "m-final", Transcript: completed.Transcript}, published, false},
		{"wrong session", completed, domain.SessionSnapshot{ID: "s2", History: published.History}, false},
		{"completed without final id", domain.RunSnapshot{Ref: ref, Status: domain.RunStatusCompleted, Transcript: completed.Transcript}, published, false},
		{"completed final not in transcript", domain.RunSnapshot{Ref: ref, Status: domain.RunStatusCompleted, FinalMessageID: "m-missing", Transcript: []domain.Message{inputMsg}}, published, false},
		{"completed final not published", completed, domain.SessionSnapshot{ID: "s1", History: []domain.Message{inputMsg}}, false},
		// Wrong-final-Run: the transcript final is an assistant
		// message from another Run (r2), while published history
		// holds a message with the same ID from this Run (r1).
		// The final itself must be this Run's message; matching
		// an ID in history is not enough.
		{"wrong final Run", domain.RunSnapshot{Ref: ref, Status: domain.RunStatusCompleted, FinalMessageID: "m-final", Transcript: []domain.Message{inputMsg, {ID: "m-final", RunID: "r2", Role: domain.MessageRoleAssistant, Text: "Other run."}}}, published, false},
		// Active-other-Run: the session holds another Run's
		// reservation. Under the host gate no Run may be active
		// while a terminal Run is reconciled, not just this Run.
		{"active other Run", completed, domain.SessionSnapshot{ID: "s1", ActiveRunID: "r2", History: published.History}, false},
		{"failed clean", failed, empty, true},
		{"failed with published history", failed, domain.SessionSnapshot{ID: "s1", History: []domain.Message{inputMsg}}, false},
		{"failed with notice", failed, domain.SessionSnapshot{ID: "s1", FailureNotices: []domain.RunFailureNotice{{Ref: ref, Status: domain.RunStatusFailed}}}, false},
		{"cancelled clean", cancelled, empty, true},
		{"cancelled with published history", cancelled, domain.SessionSnapshot{ID: "s1", History: []domain.Message{inputMsg}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyTerminalPublication(ref, tc.snap, tc.session)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("verifyTerminalPublication = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("verifyTerminalPublication = nil, want outcome_unavailable")
			}
			var cerr *CreatorError
			if !errors.As(err, &cerr) || cerr.Code != "outcome_unavailable" {
				t.Fatalf("verifyTerminalPublication = %v, want creator outcome_unavailable", err)
			}
			if cerr.RunRef != ref {
				t.Fatalf("outcome_unavailable RunRef = %+v, want %+v (the exact admitted Run)", cerr.RunRef, ref)
			}
		})
	}
}

// TestCreatorReconcileNonterminalIsUncertain verifies the single
// reconciliation path reports a still-running Run as unavailable
// with its exact ref, and persists nothing.
func TestCreatorReconcileNonterminalIsUncertain(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
			SessionID: "sess-recon", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
			RequestID: "req-recon-1", Input: "creator block",
		})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for env.fixture.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if env.fixture.count() == 0 {
		cancel()
		t.Fatal("provider request never started")
	}
	sessCtx, sessCancel := context.WithTimeout(context.Background(), testTimeout)
	defer sessCancel()
	sess, err := env.rt.LoadSession(sessCtx, "sess-recon")
	if err != nil {
		cancel()
		t.Fatalf("LoadSession = %v, want nil", err)
	}
	if sess.ActiveRunID == "" {
		cancel()
		t.Fatal("no active Run; want the blocked Run to hold the reservation")
	}
	ref := domain.RunRef{SessionID: "sess-recon", RunID: sess.ActiveRunID}
	recCtx, recCancel := context.WithTimeout(context.Background(), testTimeout)
	defer recCancel()
	_, err = env.svc.reconcile(recCtx, CreatorMessageRequest{
		SessionID: "sess-recon", WorkID: env.workID, BaseRevisionID: env.baseRev.ID,
		RequestID: "req-recon-1", Input: "creator block",
	}, ref, newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t)), nil)
	if !isCreatorError(err, "outcome_unavailable") {
		t.Fatalf("reconcile(active) = %v, want creator outcome_unavailable", err)
	}
	var cerr *CreatorError
	if !errors.As(err, &cerr) || cerr.RunRef != ref {
		t.Fatalf("reconcile(active) RunRef = %+v, want %+v (the exact admitted Run)", cerr.RunRef, ref)
	}
	propCtx, propCancel := context.WithTimeout(context.Background(), testTimeout)
	defer propCancel()
	if _, err := env.store.ProposalByRequest(propCtx, "sess-recon", "req-recon-1", env.requestHash(t, "creator block")); !isProposalNotFound(err) {
		t.Fatalf("ProposalByRequest = %v, want proposal_not_found (nothing persisted on uncertainty)", err)
	}
	cancel()
	select {
	case err := <-done:
		if !isCreatorError(err, "model_failed") {
			t.Fatalf("blocked SendMessage = %v, want creator model_failed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked SendMessage did not return after cancel")
	}
}

// TestCreatorModelFailurePreservesTypedDiagnostic verifies a failed
// Run reports its retained build/output diagnostic with the typed
// code, not a flattened model_failed. Timeout, cancellation and
// storage keep precedence over the diagnostic.
func TestCreatorModelFailurePreservesTypedDiagnostic(t *testing.T) {
	ref := domain.RunRef{SessionID: "s1", RunID: "r1"}
	failed := func(code domain.ErrorCode, message string) domain.RunSnapshot {
		return domain.RunSnapshot{
			Ref: ref, Status: domain.RunStatusFailed,
			Failure: &domain.RunError{Code: code, Message: message},
		}
	}
	cases := []struct {
		name     string
		snap     domain.RunSnapshot
		diagCode string
		want     string
	}{
		{"context_too_large diagnostic", failed(domain.ErrorModel, "model invocation failed"), "context_too_large", "context_too_large"},
		{"context_build_failed diagnostic", failed(domain.ErrorModel, "model invocation failed"), "context_build_failed", "context_build_failed"},
		{"capacity_exceeded diagnostic", failed(domain.ErrorModel, "model invocation failed"), "capacity_exceeded", "capacity_exceeded"},
		{"unknown diagnostic", failed(domain.ErrorModel, "model invocation failed"), "something_else", "context_build_failed"},
		{"no diagnostic", failed(domain.ErrorModel, "model invocation failed"), "", "model_failed"},
		{"deadline beats diagnostic", failed(domain.ErrorLimitExceeded, "run deadline exceeded"), "context_too_large", "model_timeout"},
		{"step budget", failed(domain.ErrorLimitExceeded, "run step budget exhausted"), "", "model_failed"},
		{"invocation timeout", failed(domain.ErrorModel, "model invocation timed out"), "", "model_timeout"},
		{"invocation timeout beats diagnostic", failed(domain.ErrorModel, "model invocation timed out"), "context_too_large", "model_timeout"},
		{"invocation failure is not a timeout", failed(domain.ErrorModel, "model invocation failed"), "", "model_failed"},
		{"cancelled beats diagnostic", failed(domain.ErrorCancelled, "run cancelled"), "context_too_large", "model_failed"},
		{"internal", failed(domain.ErrorInternal, "fatal"), "", "execution_failed"},
		{"storage", failed(domain.ErrorStorage, "run failed: storage error"), "", "storage_failed"},
		{"protocol without diagnostic", failed(domain.ErrorProtocol, "model protocol violation"), "", "model_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var m *ContextModel
			if tc.diagCode != "" {
				m = &ContextModel{}
				m.setDiagnostic(BuildDiagnostic{Code: tc.diagCode, Message: "diagnostic message"})
			}
			err := modelFailureError(tc.snap, m)
			if !isCreatorError(err, tc.want) {
				t.Fatalf("modelFailureError = %v, want creator %s", err, tc.want)
			}
		})
	}
}

// TestCreatorInvocationTimeoutIsModelTimeout verifies an
// invocation-only timeout is classified model_timeout end to end: a
// Run whose single model invocation exceeds its InvocationTimeout
// fails with the pinned Axiom ErrorModel "model invocation timed
// out", and modelFailureError maps that exact snapshot to
// model_timeout (HTTP 504), not model_failed. The short
// InvocationTimeout keeps the regression fast; the fixture holds the
// response open until the invocation context ends.
func TestCreatorInvocationTimeoutIsModelTimeout(t *testing.T) {
	fixture := newFixtureServer(t)
	rt := testRuntime(t, fixture, false)
	handle, err := rt.StartRun(context.Background(), rt.CreatorModel(nil), testRegistry(t), domain.RunRequest{
		SessionID: "s-inv-timeout",
		Agent:     testCreatorAgent(),
		Input:     "block please",
		Limits:    &domain.RunLimits{MaxSteps: CreatorMaxSteps, Timeout: 30 * time.Second, InvocationTimeout: 200 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("StartRun() = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Failure == nil || result.Failure.Code != domain.ErrorModel || result.Failure.Message != "model invocation timed out" {
		t.Fatalf("failure = %+v, want model_error \"model invocation timed out\"", result.Failure)
	}
	if err := modelFailureError(domain.RunSnapshot{Ref: result.Ref, Status: result.Status, Failure: result.Failure}, nil); !isCreatorError(err, "model_timeout") {
		t.Fatalf("modelFailureError = %v, want creator model_timeout", err)
	}
}

// TestCreatorToolResultBudget verifies the cumulative tool-result
// budget: many small results eventually trip it, the rejecting call
// is a PublicError the model can act on, and a few calls do not
// trip it.
func TestCreatorToolResultBudget(t *testing.T) {
	cat := testCreatorCatalog(t)
	base := &work.WorkDefinition{
		SchemaVersion: work.CurrentSchemaVersion,
		Title:         "Many Pages",
		Pages:         map[string]work.Page{},
	}
	for i := 0; i < MaxCreatorListResults+10; i++ {
		id := "page-" + strings.Repeat("a", 10) + "-" + string(rune('a'+i%26)) + string(rune('0'+i%10))
		base.Pages[id] = work.Page{Title: "Page", Layout: work.Layout{Kind: work.LayoutChat, CharacterID: "c"}}
	}
	staging := newCreatorStaging(base, cat)
	executor := listResourcesExecutor{staging: staging}
	call := func() (string, error) {
		return executor.Execute(context.Background(), domain.ToolCall{
			ID: "call-list", Name: ToolListResources, Arguments: `{"kind":"page"}`,
		})
	}
	if _, err := call(); err != nil {
		t.Fatalf("first list_resources = %v, want nil (the budget must not trip immediately)", err)
	}
	rejected := false
	for i := 0; i < 1000 && !rejected; i++ {
		_, err := call()
		if err != nil {
			var pe *tool.PublicError
			if !errors.As(err, &pe) {
				t.Fatalf("list_resources = %v, want a PublicError", err)
			}
			if !strings.Contains(pe.Message, "tool result budget exceeded") {
				t.Fatalf("PublicError = %q, want tool result budget exceeded", pe.Message)
			}
			rejected = true
		}
	}
	if !rejected {
		t.Fatalf("no call was rejected after 1000 list_resources calls (produced %d bytes, cap %d)", staging.resultBytes, MaxCreatorRunToolResultBytes)
	}
	if staging.resultBytes < MaxCreatorRunToolResultBytes {
		t.Fatalf("resultBytes = %d, want at least the %d byte budget", staging.resultBytes, MaxCreatorRunToolResultBytes)
	}
}

// TestCreatorOutputBoundFailsRun verifies a creator Run whose model
// output exceeds the Run output bound fails with the typed capacity
// outcome instead of retaining an unbounded reply.
func TestCreatorOutputBoundFailsRun(t *testing.T) {
	env := newCreatorTestEnv(t)
	err := env.sendErr(t, "sess-cap", "req-cap-1", "creator huge reply")
	if !isCreatorError(err, "capacity_exceeded") {
		t.Fatalf("SendMessage = %v, want creator capacity_exceeded", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := env.store.ProposalByRequest(ctx, "sess-cap", "req-cap-1", env.requestHash(t, "creator huge reply")); !isProposalNotFound(err) {
		t.Fatalf("ProposalByRequest = %v, want proposal_not_found (nothing persisted on a capacity failure)", err)
	}
}

// TestCreatorRunRetainedRepresentation measures the retained
// representation of one creator Run: the stored Run snapshot plus
// the session-snapshot delta the Run publishes. The 4 MiB
// reservation (CreatorRunRetainedReservationBytes) is a
// conservative admission-accounting figure, not a bound the store
// enforces, so this test verifies the measured representations stay
// inside it — for a small successful Run, for a successful Run
// retaining a near-cap reply (its published history copy retains
// the reply a second time), and for a capacity-failed Run, whose
// over-budget partial reply the engine discards instead of
// retaining.
func TestCreatorRunRetainedRepresentation(t *testing.T) {
	env := newCreatorTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	measure := func(ref domain.RunRef) (runBytes, sessionBytes int) {
		t.Helper()
		snap, err := env.rt.GetRun(ctx, ref)
		if err != nil {
			t.Fatalf("GetRun(%+v) = %v, want nil", ref, err)
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatalf("marshal Run snapshot = %v, want nil", err)
		}
		runBytes = len(raw)
		session, err := env.rt.LoadSession(ctx, ref.SessionID)
		if err != nil {
			t.Fatalf("LoadSession(%q) = %v, want nil", ref.SessionID, err)
		}
		raw, err = json.Marshal(session)
		if err != nil {
			t.Fatalf("marshal session snapshot = %v, want nil", err)
		}
		return runBytes, len(raw)
	}

	// Small successful Run: proposes and saves; publishes its
	// final message to the session.
	out := env.send(t, "sess-retained", "req-retained-1", "creator propose")
	if out.Kind != CreatorOutcomeProposalSaved {
		t.Fatalf("outcome kind = %s, want proposal_saved", out.Kind)
	}
	runBytes, sessionBytes := measure(out.Ref)
	t.Logf("successful creator Run: Run snapshot %d bytes, session snapshot %d bytes", runBytes, sessionBytes)
	if runBytes > 256*1024 {
		t.Errorf("successful Run snapshot = %d bytes, want at most 256 KiB", runBytes)
	}
	if runBytes > CreatorRunRetainedReservationBytes {
		t.Errorf("successful Run snapshot = %d bytes, want at most the %d byte reservation", runBytes, CreatorRunRetainedReservationBytes)
	}

	// Near-cap successful Run: the model answers with ~900 KiB of
	// text, just under the 1 MiB output bound. The Run snapshot
	// retains the reply, and the published history copy retains
	// it a second time, so the per-Run retained representation
	// is the Run snapshot plus the session delta.
	large := env.send(t, "sess-retained-large", "req-retained-2", "creator large reply")
	if large.Kind != CreatorOutcomeAnswer {
		t.Fatalf("outcome kind = %s, want answer", large.Kind)
	}
	largeRunBytes, largeSessionBytes := measure(large.Ref)
	t.Logf("near-cap creator Run: Run snapshot %d bytes, session snapshot %d bytes", largeRunBytes, largeSessionBytes)
	if largeRunBytes < 512*1024 {
		t.Errorf("near-cap Run snapshot = %d bytes, want more than 512 KiB (the near-cap reply must be retained)", largeRunBytes)
	}
	if largeRunBytes > CreatorRunRetainedReservationBytes {
		t.Errorf("near-cap Run snapshot = %d bytes, want at most the %d byte reservation", largeRunBytes, CreatorRunRetainedReservationBytes)
	}
	if largeSessionBytes < 512*1024 {
		t.Errorf("near-cap session snapshot = %d bytes, want more than 512 KiB (the published history copy must retain the reply)", largeSessionBytes)
	}
	if retained := largeRunBytes + largeSessionBytes; retained > CreatorRunRetainedReservationBytes {
		t.Errorf("near-cap retained representation = %d bytes (Run snapshot + session delta), want at most the %d byte reservation", retained, CreatorRunRetainedReservationBytes)
	}

	// Capacity-failed Run: the model streams ~2 MiB, the wrapper
	// trips the 1 MiB output bound, the Run fails with
	// capacity_exceeded. The engine commits no partial response
	// on a stream error, so the near-cap partial reply is not
	// retained; under Isolate the failure publishes nothing to
	// the session history.
	err := env.sendErr(t, "sess-retained", "req-retained-3", "creator huge reply")
	var cerr *CreatorError
	if !errors.As(err, &cerr) || cerr.Code != "capacity_exceeded" {
		t.Fatalf("SendMessage = %v, want creator capacity_exceeded", err)
	}
	failRunBytes, failSessionBytes := measure(cerr.RunRef)
	t.Logf("capacity-failed creator Run: Run snapshot %d bytes, session snapshot %d bytes (delta %d bytes)", failRunBytes, failSessionBytes, failSessionBytes-sessionBytes)
	if failRunBytes > 256*1024 {
		t.Errorf("capacity-failed Run snapshot = %d bytes, want at most 256 KiB (the over-budget partial reply must not be retained)", failRunBytes)
	}
	if delta := failSessionBytes - sessionBytes; delta > 64*1024 {
		t.Errorf("capacity-failed session delta = %d bytes, want at most 64 KiB", delta)
	}
}

// TestCreatorTraceNeverCaptured verifies the fail-closed creator
// trace policy: with DebugTrace enabled, a creator Run captures no
// traces, while a character Run on the same runtime still does.
func TestCreatorTraceNeverCaptured(t *testing.T) {
	env := newCreatorTestEnvTraced(t)
	out := env.send(t, "sess-trace", "req-trace-1", "creator list")
	if out.Kind != CreatorOutcomeAnswer {
		t.Fatalf("creator Kind = %q, want answer", out.Kind)
	}
	if traces := env.rt.Traces().List("sess-trace"); len(traces) != 0 {
		t.Fatalf("creator traces = %d, want 0 (creator Runs never capture traces)", len(traces))
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	handle, _, err := env.rt.StartCharacterRun(ctx, "sess-trace-char", "hello", "You are a librarian.", nil)
	if err != nil {
		t.Fatalf("StartCharacterRun = %v, want nil", err)
	}
	result := waitResult(t, handle)
	if result.Status != domain.RunStatusCompleted {
		t.Fatalf("character status = %s, want completed", result.Status)
	}
	if traces := env.rt.Traces().List("sess-trace-char"); len(traces) == 0 {
		t.Fatal("character traces = 0, want at least 1 (character Runs still capture with DebugTrace on)")
	}
}

// TestCreatorReadResourceRejectsInvalidID verifies a read_resource
// ID outside the stable resource ID rules is a fixed PublicError,
// and a missing resource is a fixed diagnostic that never echoes
// the model-provided ID.
func TestCreatorReadResourceRejectsInvalidID(t *testing.T) {
	env := newCreatorTestEnv(t)
	staging := newCreatorStaging(env.baseRev.Definition, testCreatorCatalog(t))
	executor := readResourceExecutor{staging: staging}
	_, err := executor.Execute(context.Background(), domain.ToolCall{
		ID: "call-read", Name: ToolReadResource, Arguments: `{"kind":"page","id":"../../etc/passwd"}`,
	})
	var pe *tool.PublicError
	if !errors.As(err, &pe) {
		t.Fatalf("Execute = %v, want a PublicError", err)
	}
	if pe.Message != "resource id is invalid" {
		t.Fatalf("PublicError = %q, want resource id is invalid", pe.Message)
	}
	_, err = executor.Execute(context.Background(), domain.ToolCall{
		ID: "call-read", Name: ToolReadResource, Arguments: `{"kind":"page","id":"missing"}`,
	})
	if !errors.As(err, &pe) {
		t.Fatalf("Execute = %v, want a PublicError", err)
	}
	if pe.Message != "resource not found: page" {
		t.Fatalf("PublicError = %q, want resource not found: page (kind only, never the raw ID)", pe.Message)
	}
}

// TestCreatorInstructionsLastAttemptWording verifies the tool
// guidance states last-attempt semantics: a failed attempt leaves
// nothing staged, so only the last attempt's candidate can persist
// when that attempt succeeded.
func TestCreatorInstructionsLastAttemptWording(t *testing.T) {
	instructions := creatorInstructions("work-1", "rev-1", nil)
	if strings.Contains(instructions, "last successful") {
		t.Fatalf("instructions = %q, want no 'last successful' wording", instructions)
	}
	if !strings.Contains(instructions, "only the last attempt's candidate can be persisted") {
		t.Fatalf("instructions = %q, want last-attempt wording", instructions)
	}
	var schema struct {
		Description string `json:"description"`
	}
	defs := creatorToolDefinitions()
	for _, def := range defs {
		if def.Name != ToolProposeChanges {
			continue
		}
		if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
			t.Fatalf("unmarshal propose schema = %v", err)
		}
	}
	if strings.Contains(schema.Description, "last successful") {
		t.Fatalf("propose schema = %q, want no 'last successful' wording", schema.Description)
	}
	if !strings.Contains(schema.Description, "only the last attempt's candidate can be persisted") {
		t.Fatalf("propose schema = %q, want last-attempt wording", schema.Description)
	}
}
