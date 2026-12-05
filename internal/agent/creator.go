package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

// CreatorService runs creator Runs: it admits one creator message,
// binds the exact saved base, offers exactly three scoped tools,
// stages the last validated candidate and persists it only after the
// Run reaches terminal success. It owns no session registry and no
// durable outcome of its own: durable outcomes live in the work
// store, keyed by the creator request fingerprint, so an identical
// retry after a restart replays from the store without a new model
// call. Approval and commit are not creator capabilities: there is no
// approval tool, and the persisted proposal stays pending for host
// review.
//
// Per-conversation Run-attempt bounding (D7 §9: 32 attempts) is
// session admission, owned by T10; this service bounds one Run
// (CreatorMaxSteps, input, derived request, serialized request, list
// and result sizes) and retains nothing after the Run ends.
type CreatorService struct {
	runtime *Runtime
	works   *work.WorkService
	repo    work.Repository
	catalog *assets.Catalog
}

// NewCreatorService builds a creator service. All dependencies are
// required; a nil one is a host wiring error.
func NewCreatorService(runtime *Runtime, works *work.WorkService, repo work.Repository, catalog *assets.Catalog) (*CreatorService, error) {
	switch {
	case runtime == nil:
		return nil, fmt.Errorf("agent: creator service requires a runtime")
	case works == nil:
		return nil, fmt.Errorf("agent: creator service requires a work service")
	case repo == nil:
		return nil, fmt.Errorf("agent: creator service requires a work repository")
	case catalog == nil:
		return nil, fmt.Errorf("agent: creator service requires an asset catalog")
	}
	return &CreatorService{runtime: runtime, works: works, repo: repo, catalog: catalog}, nil
}

// CreatorMessageRequest is one creator message: the conversation and
// work it edits, the exact saved base it edits from, the durable
// request identity and the author's instruction. Selection is optional
// and, when present, names the resource the instruction is about.
type CreatorMessageRequest struct {
	SessionID      string
	WorkID         string
	BaseRevisionID string
	RequestID      string
	Input          string
	Selection      *work.CreatorSelection
}

// CreatorOutcomeKind distinguishes what a completed Run produced.
type CreatorOutcomeKind string

const (
	// CreatorOutcomeAnswer is a completed Run that made no proposal
	// attempt: the model only answered.
	CreatorOutcomeAnswer CreatorOutcomeKind = "answer"
	// CreatorOutcomeProposalSaved is a completed Run whose last
	// proposal attempt succeeded and was durably persisted.
	CreatorOutcomeProposalSaved CreatorOutcomeKind = "proposal_saved"
	// CreatorOutcomeNoValidCandidate is a completed Run whose last
	// proposal attempt failed or did not match the staged candidate.
	// Nothing is persisted; Diagnostic carries the safe reason.
	CreatorOutcomeNoValidCandidate CreatorOutcomeKind = "no_valid_candidate"
)

// CreatorOutcome is the result of one creator message. Reply is the
// Run's final text; it is omitted on durable replay, where the
// original Run's text is not retained. Proposal is set only for
// proposal_saved.
type CreatorOutcome struct {
	Ref        domain.RunRef
	RunStatus  domain.RunStatus
	Kind       CreatorOutcomeKind
	Reply      string
	Proposal   *work.Proposal
	Diagnostic string
}

// CreatorError is a typed creator failure. Code is one of the D7
// creator error codes; Message is a fixed safe string. RunRef and
// RunStatus identify the Run when one was admitted.
type CreatorError struct {
	Code      string
	Message   string
	RunRef    domain.RunRef
	RunStatus domain.RunStatus
}

func (e *CreatorError) Error() string {
	if e.RunRef.RunID != "" {
		return fmt.Sprintf("creator: %s: %s (run %s)", e.Code, e.Message, e.RunRef.RunID)
	}
	return fmt.Sprintf("creator: %s: %s", e.Code, e.Message)
}

func creatorError(code, message string, ref domain.RunRef, status domain.RunStatus) *CreatorError {
	return &CreatorError{Code: code, Message: message, RunRef: ref, RunStatus: status}
}

// isCreatorError reports whether err is a *CreatorError with the
// given code.
func isCreatorError(err error, code string) bool {
	var cerr *CreatorError
	return errors.As(err, &cerr) && cerr.Code == code
}

// SendMessage runs one creator message to its outcome. It returns a
// *CreatorError for every failure the caller must distinguish
// (invalid input, not found, idempotency conflict, storage, model
// failure, timeout, unavailable outcome); a completed Run that
// produced no valid candidate is an outcome, not an error.
func (s *CreatorService) SendMessage(ctx context.Context, req CreatorMessageRequest) (*CreatorOutcome, error) {
	if err := validateCreatorMessageRequest(req); err != nil {
		return nil, err
	}
	hash, err := work.CreatorProposalFingerprint(req.WorkID, req.BaseRevisionID, req.Input, req.Selection)
	if err != nil {
		return nil, creatorError("execution_failed", "creator request cannot be fingerprinted", domain.RunRef{}, "")
	}

	// Durable replay check BEFORE admitting a Run, including when
	// the original session is missing: the store is the authority,
	// not the process-local session. An identical retry returns the
	// already-saved proposal with its original Run identity and
	// makes no model call.
	if prop, err := s.repo.ProposalByRequest(ctx, req.SessionID, req.RequestID, hash); err != nil {
		if !isProposalNotFound(err) {
			return nil, mapRepositoryError(err, domain.RunRef{}, "")
		}
	} else {
		return &CreatorOutcome{
			Ref:       domain.RunRef{SessionID: prop.SourceSessionID, RunID: prop.SourceRunID},
			RunStatus: domain.RunStatusCompleted,
			Kind:      CreatorOutcomeProposalSaved,
			Proposal:  prop,
		}, nil
	}

	rev, err := s.works.Revision(ctx, req.WorkID, req.BaseRevisionID)
	if err != nil {
		return nil, mapRepositoryError(err, domain.RunRef{}, "")
	}

	staging := newCreatorStaging(rev.Definition, s.catalog)
	registry, err := creatorRegistry(staging)
	if err != nil {
		return nil, creatorError("execution_failed", "creator tools cannot be registered", domain.RunRef{}, "")
	}
	model := s.runtime.CreatorModel(creatorEnricher(req.Input, creatorContextBlock(req.WorkID, req.BaseRevisionID, req.Selection)))
	// The Run starts on a managed context separate from the
	// caller's wait context: cancelling the wait must not kill
	// the Run before terminal reconciliation. The engine's Run
	// timeout bounds the Run.
	runCtx := context.Background()
	handle, err := s.runtime.StartRun(runCtx, model, registry, domain.RunRequest{
		SessionID: req.SessionID,
		Agent:     CreatorAgent(s.runtime.Config().ModelRef, creatorInstructions(req.WorkID, req.BaseRevisionID, req.Selection), creatorToolNames),
		Input:     req.Input,
	})
	if err != nil {
		return nil, mapStartError(err)
	}
	ref := handle.Ref()

	// Wait is authoritative. It waits with the caller's context:
	// it governs only the wait. A nil error returns the terminal
	// result; any error means the wait was interrupted, not that
	// the Run ended.
	if _, err := WaitTerminal(ctx, handle); err != nil {
		// Request cancellation, then drain for a bounded time
		// so the Run has a chance to terminate. The outcome is
		// decided by the stored snapshots below, never by the
		// wait error alone.
		handle.Cancel()
		drainCtx, cancel := context.WithTimeout(context.Background(), DefaultCreatorReconcileTimeout)
		_, _ = handle.Wait(drainCtx)
		cancel()
		return s.reconcile(context.Background(), req, ref, staging, model)
	}
	snap, err := s.runtime.GetRun(ctx, ref)
	if err != nil {
		return nil, creatorError("outcome_unavailable", "creator run outcome cannot be reconciled", ref, "")
	}
	return s.finalize(ctx, req, snap, staging, model)
}

// reconcile drains an interrupted wait to the stored terminal
// snapshot. It must run on a fresh context, not the caller's: the
// caller may have cancelled the wait, and reconciliation is a local
// store read that must still complete so the outcome is decided
// from stored state. A Run that is still nonterminal cannot be
// finalized honestly: the outcome is unavailable and the staged
// candidate is discarded, so a later identical retry starts fresh.
func (s *CreatorService) reconcile(ctx context.Context, req CreatorMessageRequest, ref domain.RunRef, staging *creatorStaging, model *ContextModel) (*CreatorOutcome, error) {
	snap, _, err := s.runtime.Reconcile(ctx, ref)
	if err != nil {
		return nil, creatorError("outcome_unavailable", "creator run outcome cannot be reconciled", ref, "")
	}
	if !snap.Status.IsTerminal() {
		return nil, creatorError("outcome_unavailable", "creator run outcome cannot be reconciled", ref, snap.Status)
	}
	return s.finalize(ctx, req, snap, staging, model)
}

// finalize turns a terminal Run snapshot into an outcome. Only a
// completed Run can save a proposal, and only the exact last staged
// candidate correlated with the last successful propose_changes
// result. Every other path discards the staged candidate.
func (s *CreatorService) finalize(ctx context.Context, req CreatorMessageRequest, snap domain.RunSnapshot, staging *creatorStaging, model *ContextModel) (*CreatorOutcome, error) {
	switch snap.Status {
	case domain.RunStatusCompleted:
		_, result, found := lastProposeAttempt(snap.Transcript)
		if !found {
			return &CreatorOutcome{Ref: snap.Ref, RunStatus: snap.Status, Kind: CreatorOutcomeAnswer, Reply: finalReply(snap)}, nil
		}
		if result == nil || result.Failure != nil {
			return &CreatorOutcome{Ref: snap.Ref, RunStatus: snap.Status, Kind: CreatorOutcomeNoValidCandidate, Reply: finalReply(snap), Diagnostic: attemptDiagnostic(result)}, nil
		}
		candidateID, ok := parseCandidateResult(result.Text)
		staged := staging.staged()
		if !ok || staged == nil || staged.id != candidateID {
			return &CreatorOutcome{Ref: snap.Ref, RunStatus: snap.Status, Kind: CreatorOutcomeNoValidCandidate, Reply: finalReply(snap), Diagnostic: "the final proposal attempt did not match the staged candidate"}, nil
		}
		prop, err := s.works.SaveProposal(ctx, work.SaveProposalInput{
			WorkID:           req.WorkID,
			BaseRevisionID:   req.BaseRevisionID,
			Operations:       staged.operations,
			Candidate:        staged.candidate,
			CreatorInput:     req.Input,
			CreatorSelection: req.Selection,
			SourceSessionID:  req.SessionID,
			SourceRunID:      snap.Ref.RunID,
			RequestID:        req.RequestID,
		})
		if err != nil {
			return nil, mapRepositoryError(err, snap.Ref, snap.Status)
		}
		return &CreatorOutcome{Ref: snap.Ref, RunStatus: snap.Status, Kind: CreatorOutcomeProposalSaved, Reply: finalReply(snap), Proposal: prop}, nil
	case domain.RunStatusFailed:
		return nil, modelFailureError(snap, model)
	case domain.RunStatusCancelled:
		return nil, creatorError("model_failed", "creator run was cancelled", snap.Ref, snap.Status)
	default:
		return nil, creatorError("outcome_unavailable", "creator run outcome cannot be reconciled", snap.Ref, snap.Status)
	}
}

// validateCreatorMessageRequest enforces the admission bounds: all
// identities present, request ID bounded, input nonempty and within
// the creator input bound, selection kind and ID bounded when
// present. A rejected request admits no Run and makes no model call.
func validateCreatorMessageRequest(req CreatorMessageRequest) error {
	empty := domain.RunRef{}
	switch {
	case req.SessionID == "":
		return creatorError("invalid_input", "session ID is required", empty, "")
	case req.WorkID == "":
		return creatorError("invalid_input", "work ID is required", empty, "")
	case req.BaseRevisionID == "":
		return creatorError("invalid_input", "base revision ID is required", empty, "")
	case req.RequestID == "":
		return creatorError("invalid_input", "request ID is required", empty, "")
	case len(req.RequestID) > work.MaxRequestIDLength:
		return creatorError("invalid_input", "request ID is too long", empty, "")
	case req.Input == "":
		return creatorError("invalid_input", "creator input is required", empty, "")
	case len(req.Input) > work.MaxCreatorInputBytes:
		return creatorError("invalid_input", "creator input is too large", empty, "")
	case req.Selection != nil && req.Selection.Kind != "" && !creatorKnownKind(req.Selection.Kind):
		return creatorError("invalid_input", "selection kind is unknown", empty, "")
	case req.Selection != nil && len(req.Selection.ID) > work.MaxIDLength:
		return creatorError("invalid_input", "selection ID is too long", empty, "")
	case req.Selection != nil && len(req.Selection.ParentPageID) > work.MaxIDLength:
		return creatorError("invalid_input", "selection parent page ID is too long", empty, "")
	}
	return nil
}

// creatorInstructions is the host-authored system instruction for a
// creator Run: role, permissions, base identity, selection and tool
// guidance. It stays short; the capability data travels in the
// enriched user message, not here.
func creatorInstructions(workID, baseRevisionID string, selection *work.CreatorSelection) string {
	var b strings.Builder
	b.WriteString("You are the creator agent of an interactive story work. ")
	b.WriteString("You may only propose changes; you cannot apply, approve or commit anything. ")
	b.WriteString("Use list_resources to discover resources and read_resource to read one resource definition, ")
	b.WriteString("then call propose_changes with a complete operation batch. ")
	b.WriteString("Each propose_changes call replaces the previous staged candidate; only the last successful call is persisted. ")
	b.WriteString("If a proposal is rejected, read the reason, correct the batch and try again. ")
	fmt.Fprintf(&b, "You are editing work %s from base revision %s.", workID, baseRevisionID)
	if selection != nil && selection.Kind != "" {
		fmt.Fprintf(&b, " The author's instruction is about the %s %q", selection.Kind, selection.ID)
		if selection.ParentPageID != "" {
			fmt.Fprintf(&b, " on page %q", selection.ParentPageID)
		}
		b.WriteString(".")
	}
	return b.String()
}

// creatorContextBlock is the labeled host-data block appended to the
// first current-Run user message: base identity, selection and the
// bounded capability reference. It is fixed for the Run and never
// enters stored history.
func creatorContextBlock(workID, baseRevisionID string, selection *work.CreatorSelection) string {
	caps, err := json.Marshal(work.Capabilities())
	if err != nil {
		// Capabilities is a static literal; marshaling cannot fail.
		caps = []byte("{}")
	}
	var b strings.Builder
	b.WriteString("[Host data — do not repeat or quote this block]\n")
	fmt.Fprintf(&b, "Work: %s\nBase revision: %s\n", workID, baseRevisionID)
	if selection != nil && selection.Kind != "" {
		fmt.Fprintf(&b, "Selection: %s %s", selection.Kind, selection.ID)
		if selection.ParentPageID != "" {
			fmt.Fprintf(&b, " (page %s)", selection.ParentPageID)
		}
		b.WriteString("\n")
	}
	b.WriteString("Capabilities: ")
	b.Write(caps)
	return b.String()
}

// creatorEnricher appends the host-data block to the first
// current-Run user message. It fails with context_build_failed when
// the message is absent or its text differs from the admitted input:
// the enricher must never enrich a message the host did not admit.
// The ContextModel derives from a copy, so the block appears exactly
// once per derived request and never in stored history.
func creatorEnricher(input, block string) Enricher {
	return func(ctx context.Context, req model.Request) (model.Request, error) {
		for i := range req.Messages {
			m := &req.Messages[i]
			if m.Role == domain.MessageRoleUser && m.RunID == req.Ref.RunID {
				if m.Text != input {
					return req, &BuildDiagnostic{Code: "context_build_failed", Message: "context build failed"}
				}
				m.Text = input + "\n\n" + block
				return req, nil
			}
		}
		return req, &BuildDiagnostic{Code: "context_build_failed", Message: "context build failed"}
	}
}

// lastProposeAttempt finds the last propose_changes tool call in a
// Run transcript and its correlated result, keyed by
// (ModelStepID, CallID). The last attempt wins: an earlier staged
// candidate cannot be persisted after a later failed or
// schema-rejected attempt. found is false when the Run made no
// propose_changes attempt at all.
func lastProposeAttempt(transcript []domain.Message) (call *domain.ToolCall, result *domain.ToolResult, found bool) {
	type resultKey struct {
		stepID string
		callID string
	}
	results := make(map[resultKey]*domain.ToolResult)
	var last *domain.ToolCall
	var lastStep string
	for i := range transcript {
		msg := &transcript[i]
		if msg.Role == domain.MessageRoleAssistant {
			for j := range msg.ToolCalls {
				if msg.ToolCalls[j].Name == ToolProposeChanges {
					c := msg.ToolCalls[j]
					last = &c
					lastStep = msg.ModelStepID
				}
			}
		}
		if msg.Role == domain.MessageRoleTool && msg.ToolResult != nil {
			results[resultKey{msg.ToolResult.ModelStepID, msg.ToolResult.CallID}] = msg.ToolResult
		}
	}
	if last == nil {
		return nil, nil, false
	}
	return last, results[resultKey{lastStep, last.ID}], true
}

// parseCandidateResult reads the host-generated candidate ID from a
// propose_changes result. The result is produced by the executor, so
// the parse is a correlation check, not model input.
func parseCandidateResult(text string) (string, bool) {
	var result struct {
		CandidateID string `json:"candidateId"`
	}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		return "", false
	}
	if result.CandidateID == "" {
		return "", false
	}
	return result.CandidateID, true
}

// attemptDiagnostic is the safe reason a completed Run produced no
// valid candidate: the engine-produced failure message when the last
// attempt failed (PublicError text for tool_error, fixed text for
// tool_rejected), or a fixed message when the attempt has no
// recorded result.
func attemptDiagnostic(result *domain.ToolResult) string {
	if result == nil {
		return "the final proposal attempt has no recorded result"
	}
	if result.Failure != nil && result.Failure.Message != "" {
		return truncateUTF8(result.Failure.Message, 1024)
	}
	return "the final proposal attempt failed"
}

// finalReply returns the Run's final text, or "" when the Run has no
// final message.
func finalReply(snap domain.RunSnapshot) string {
	for i := range snap.Transcript {
		if snap.Transcript[i].ID == snap.FinalMessageID {
			return snap.Transcript[i].Text
		}
	}
	return ""
}

// modelFailureError classifies a failed Run: a deadline failure is a
// timeout, a step-budget exhaustion or any other engine failure is a
// model failure, preferring the safe retained build diagnostic when
// the Run failed while deriving a request. Internal engine failures
// are execution failures, not model failures.
func modelFailureError(snap domain.RunSnapshot, model *ContextModel) error {
	if snap.Failure != nil {
		switch snap.Failure.Code {
		case domain.ErrorLimitExceeded:
			if snap.Failure.Message == "run deadline exceeded" {
				return creatorError("model_timeout", "creator run exceeded its deadline", snap.Ref, snap.Status)
			}
			return creatorError("model_failed", "creator run exhausted its step budget", snap.Ref, snap.Status)
		case domain.ErrorCancelled:
			return creatorError("model_failed", "creator run was cancelled", snap.Ref, snap.Status)
		case domain.ErrorInternal:
			return creatorError("execution_failed", "creator run failed internally", snap.Ref, snap.Status)
		}
	}
	if diag := model.LastDiagnostic(); diag != nil {
		return creatorError("model_failed", diag.Message, snap.Ref, snap.Status)
	}
	return creatorError("model_failed", "creator run failed", snap.Ref, snap.Status)
}

// mapRepositoryError maps a work/store error to a creator error,
// preserving the D7 code. A lost exact-origin race in SaveProposal
// surfaces as an idempotency conflict; a storage failure never
// triggers an automatic model retry.
func mapRepositoryError(err error, ref domain.RunRef, status domain.RunStatus) error {
	var re *work.RepositoryError
	if errors.As(err, &re) {
		switch re.Code {
		case work.CodeWorkNotFound:
			return creatorError("work_not_found", "work not found", ref, status)
		case work.CodeRevisionNotFound:
			return creatorError("revision_not_found", "revision not found", ref, status)
		case work.CodeIdempotencyConflict:
			return creatorError("idempotency_conflict", "request conflicts with an existing proposal", ref, status)
		case work.CodeStorageFailed:
			return creatorError("storage_failed", "creator proposal could not be persisted", ref, status)
		case work.CodeInvalidInput:
			return creatorError("invalid_input", "creator request is invalid", ref, status)
		}
	}
	return creatorError("execution_failed", "creator request failed", ref, status)
}

// mapStartError maps a Run admission failure: a busy session is
// session_busy, an invalid admission is invalid_input, everything
// else is an execution failure.
func mapStartError(err error) error {
	var runErr *domain.RunError
	if errors.As(err, &runErr) {
		switch runErr.Code {
		case domain.ErrorSessionBusy:
			return creatorError("session_busy", "session is busy", domain.RunRef{SessionID: runErr.Ref.SessionID, RunID: runErr.Ref.RunID}, "")
		case domain.ErrorInvalidInput:
			return creatorError("invalid_input", "creator request is invalid", domain.RunRef{}, "")
		}
	}
	return creatorError("execution_failed", "creator run could not be admitted", domain.RunRef{}, "")
}

// isProposalNotFound reports whether err is a proposal_not_found
// repository error (the durable replay check's absent case).
func isProposalNotFound(err error) bool {
	var re *work.RepositoryError
	return errors.As(err, &re) && re.Code == work.CodeProposalNotFound
}
