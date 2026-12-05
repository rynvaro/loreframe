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

// TestCreatorRegistryExactlyThreeTools verifies the creator registers
// exactly the three scoped tools: no apply, approve or commit tool
// exists, so the creator cannot directly approve or commit.
func TestCreatorRegistryExactlyThreeTools(t *testing.T) {
	env := newCreatorTestEnv(t)
	defs := creatorToolDefinitions()
	if len(defs) != 3 {
		t.Fatalf("len(definitions) = %d, want 3", len(defs))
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
	for _, forbidden := range []string{"apply_changes", "approve", "commit", "apply_proposal"} {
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
// exactly the three tool definitions.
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
	// The provider request carries exactly the three creator tools.
	if got := env.wireToolNames(t, 0); len(got) != 3 || got[0] != ToolListResources || got[1] != ToolReadResource || got[2] != ToolProposeChanges {
		t.Fatalf("wire tools = %v, want [list_resources read_resource propose_changes]", got)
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
		// Cancelling the Start context cancels the Run; the
		// terminal snapshot may still be publishing when
		// reconciliation runs, so either terminal outcome is
		// honest. Nothing must be persisted either way.
		if err != nil && !isCreatorError(err, "model_failed") && !isCreatorError(err, "outcome_unavailable") {
			t.Fatalf("blocked SendMessage = %v, want model_failed or outcome_unavailable", err)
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
