package agent

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/rynvaro/axiom"
	openai "github.com/rynvaro/axiom/adapters/openai"
	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/axiom/store"
	"github.com/rynvaro/axiom/store/memory"
	"github.com/rynvaro/axiom/tool"
)

// Runtime is the Loreframe-side composition of one Axiom integration:
// one shared memory Store, one provider model, one bounded trace
// store and the agent definitions. It owns no Run state: every Run
// gets a fresh Kernel bound at construction time, and the Store
// serializes admission per Session. A Runtime is safe for concurrent
// use.
//
// The creator model is a second provider-model instance built
// without a trace store: creator Runs never capture debug traces,
// fail-closed until T10 redaction safety lands. Character Runs use
// the traced model when DebugTrace is enabled. Both models share the
// configuration and enforce the serialized-request bound; only the
// capture differs.
type Runtime struct {
	cfg          ProviderConfig
	store        store.Store
	deleter      store.SessionDeleter
	model        *openai.Model
	creatorModel *openai.Model
	traces       *TraceStore
	empty        *tool.StaticRegistry
}

// NewRuntime builds the integration from cfg and fails configuration
// clearly when the provider is not configured or the shared Store
// does not support the required session-deletion lifecycle. The
// provider model is built once and reused by every Run; the HTTP
// client always carries the size-bound transport, and the bounded
// trace transport captures outgoing bodies only when DebugTrace is
// enabled. ProviderConfig validation lives in buildProviderModel,
// the single construction path.
func NewRuntime(cfg ProviderConfig) (*Runtime, error) {
	s := memory.New()
	deleter, ok := s.(store.SessionDeleter)
	if !ok {
		return nil, errors.New("agent: shared store does not support session deletion")
	}
	traces := NewTraceStore()
	var capture *TraceStore
	if cfg.DebugTrace {
		capture = traces
	}
	m, err := buildProviderModel(cfg, capture)
	if err != nil {
		return nil, err
	}
	// The creator model never captures traces: creator Runs carry
	// authored work content the trace redaction review (T10) has
	// not cleared yet, so the fail-closed policy is enforced by
	// construction, not by a flag a caller could forget. The
	// serialized-request bound still applies: it is independent of
	// capture.
	creatorModel, err := buildProviderModel(cfg, nil)
	if err != nil {
		return nil, err
	}
	return &Runtime{
		cfg:          cfg,
		store:        s,
		deleter:      deleter,
		model:        m,
		creatorModel: creatorModel,
		traces:       traces,
		empty:        tool.NewStaticRegistry(),
	}, nil
}

// Store returns the shared memory Store. It is the canonical
// active-session history for all Runs of this Runtime.
func (r *Runtime) Store() store.Store { return r.store }

// Traces returns the bounded local debug trace store.
func (r *Runtime) Traces() *TraceStore { return r.traces }

// Config returns the provider configuration this Runtime was built
// with. The API key is never copied into logs or traces by this
// package.
func (r *Runtime) Config() ProviderConfig { return r.cfg }

// EmptyRegistry returns the shared non-nil empty registry used by
// character Runs (AllowedTools=[]). It is immutable: no tool is ever
// registered into it, so sharing it across Runs is safe.
func (r *Runtime) EmptyRegistry() *tool.StaticRegistry { return r.empty }

// CharacterModel returns a fresh per-Run ContextModel wrapping the
// provider model. enrich derives the invocation request; nil means
// transparent pass-through. The wrapper is never shared across Runs.
func (r *Runtime) CharacterModel(enrich Enricher) *ContextModel {
	return &ContextModel{Inner: r.model, Enrich: enrich}
}

// CreatorModel returns a fresh per-Run ContextModel wrapping the
// creator provider model. enrich derives the invocation request; nil
// means transparent pass-through. The wrapper is never shared across
// Runs. The creator model never captures debug traces (see
// NewRuntime): creator Runs are untraced until T10 redaction safety.
func (r *Runtime) CreatorModel(enrich Enricher) *ContextModel {
	return &ContextModel{Inner: r.creatorModel, Enrich: enrich}
}

// CharacterAgent returns the agent definition for one character
// dialogue Run: text only, one model invocation, Isolate failure
// history. instructions are host-authored; the character persona and
// opening come from the admitted work (T07) and are passed in here.
func CharacterAgent(modelRef, instructions string) domain.AgentDefinition {
	return domain.AgentDefinition{
		ID:           "loreframe-character",
		Instructions: instructions,
		ModelRef:     modelRef,
		AllowedTools: []string{},
		DefaultLimits: domain.RunLimits{
			MaxSteps:          CharacterMaxSteps,
			Timeout:           RunTimeout,
			InvocationTimeout: InvocationTimeout,
		},
		FailureHistoryPolicy: domain.FailureHistoryIsolate,
	}
}

// CreatorAgent returns the agent definition for one creator Run:
// scoped tools (registered by T08), up to CreatorMaxSteps
// invocations, Isolate failure history. instructions are
// host-authored; scoped capability and selection data are supplied
// per Run by the caller.
func CreatorAgent(modelRef, instructions string, allowedTools []string) domain.AgentDefinition {
	return domain.AgentDefinition{
		ID:           "loreframe-creator",
		Instructions: instructions,
		ModelRef:     modelRef,
		AllowedTools: allowedTools,
		DefaultLimits: domain.RunLimits{
			MaxSteps:          CreatorMaxSteps,
			Timeout:           RunTimeout,
			InvocationTimeout: InvocationTimeout,
		},
		FailureHistoryPolicy: domain.FailureHistoryIsolate,
	}
}

// StartRun admits one Run with a fresh Kernel bound to the given
// model wrapper, registry and the shared Store. The input is checked
// against the host byte bound before admission, so an oversized input
// never reaches the provider. The returned handle is bound to exactly
// that Run; Wait on it is authoritative for the terminal outcome.
func (r *Runtime) StartRun(ctx context.Context, m model.Model, registry tool.Registry, req domain.RunRequest) (axiom.RunHandle, error) {
	if err := ValidateInput(req.Input); err != nil {
		return nil, err
	}
	kernel, err := axiom.NewKernel(m, registry, r.store)
	if err != nil {
		return nil, err
	}
	return kernel.Start(ctx, req)
}

// StartCharacterRun admits one text-only character dialogue Run in
// sessionID with a fresh per-Run ContextModel and the shared empty
// registry. enrich derives the invocation request; nil means
// transparent pass-through. The returned ContextModel is the Run's
// wrapper: the caller owns it and reads its diagnostic with
// LastDiagnostic after terminal reconciliation. The wrapper is never
// shared across Runs.
func (r *Runtime) StartCharacterRun(ctx context.Context, sessionID, input, instructions string, enrich Enricher) (axiom.RunHandle, *ContextModel, error) {
	wrapper := r.CharacterModel(enrich)
	handle, err := r.StartRun(ctx,
		wrapper,
		r.empty,
		domain.RunRequest{
			SessionID: sessionID,
			Agent:     CharacterAgent(r.cfg.ModelRef, instructions),
			Input:     input,
		})
	if err != nil {
		return nil, nil, err
	}
	return handle, wrapper, nil
}

// MeasureRetained measures the retained representation of one Run:
// the stored Run snapshot plus the published history copy (the
// session-history messages and failure notices from this Run). Both
// are measured as their JSON encoding, matching the measurement in
// TestCreatorRunRetainedRepresentation. A missing Run reports a
// not_found error; a missing session means the history copy is gone
// with it, so only the Run snapshot is measured. The measure is an
// admission-accounting figure, not a store invariant: the Run
// snapshot and the history copy are the two places a Run's content
// is retained.
func (r *Runtime) MeasureRetained(ctx context.Context, ref domain.RunRef) (int64, error) {
	snap, err := r.store.LoadRun(ctx, ref)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return 0, err
	}
	total := int64(len(raw))
	session, err := r.store.LoadSession(ctx, ref.SessionID)
	if err != nil {
		if isNotFound(err) {
			return total, nil
		}
		return 0, err
	}
	for i := range session.History {
		if session.History[i].RunID == ref.RunID {
			raw, err := json.Marshal(session.History[i])
			if err != nil {
				return 0, err
			}
			total += int64(len(raw))
		}
	}
	for i := range session.FailureNotices {
		notice := &session.FailureNotices[i]
		if notice.Failure != nil && notice.Failure.Ref.RunID == ref.RunID {
			raw, err := json.Marshal(notice)
			if err != nil {
				return 0, err
			}
			total += int64(len(raw))
		}
	}
	return total, nil
}

// MeasureHostRetained returns the exact trace bytes retained for
// one session: the stored request bodies plus the encoded turn
// traces. It is infallible — an in-memory store read — so callers
// refresh the admission gate's host-retained level from it without
// a failure path. A nil trace store (offline mode) retains
// nothing.
//
// Trace bytes are accounted separately from the per-Run
// reservation because they do not fit inside it: a session may
// retain up to 8 MiB of traces (32 records at 256 KiB each) while
// the reservation is 4 MiB per Run. The pending creator outcome
// staging, by contrast, is transient and bounded by the existing
// candidate and tool-result caps (at most ~1.5 MiB measured in
// practice), so it fits within the 4 MiB reservation headroom and
// needs no separate level. The retained creator request outcome
// record is likewise not in this level: it is part of its Run's
// retained footprint, and the manager folds its measured bytes
// into the Run's settle measurement (see CreatorSessions.settle),
// so the reservation must cover the Run plus its record.
func (r *Runtime) MeasureHostRetained(sessionID string) int64 {
	if r.traces == nil {
		return 0
	}
	return r.traces.RetainedBytes(sessionID)
}

// GetRun returns the stored snapshot of a Run. It is a straight
// Store lookup; a missing Run reports not_found.
func (r *Runtime) GetRun(ctx context.Context, ref domain.RunRef) (domain.RunSnapshot, error) {
	return r.store.LoadRun(ctx, ref)
}

// LoadSession returns the stored snapshot of a Session, including
// its published history and active Run reservation.
func (r *Runtime) LoadSession(ctx context.Context, sessionID string) (domain.SessionSnapshot, error) {
	return r.store.LoadSession(ctx, sessionID)
}

// DeleteIdleSession removes one idle Session aggregate: its Session
// record, published history, failure notices and all Run records.
// A missing Session is idempotent success. A Session with an active
// Run reports session_busy and mutates nothing; the caller must keep
// admission fenced and retry after terminal reconciliation, never
// force-abort the Run. Deletion is not secure erasure, and it does
// not reserve the ID: a fresh conversation must use a fresh Session
// ID, and host admission fencing must prevent late requests from
// targeting the deleted conversation. The session's debug traces are
// released only when the store deletion succeeds: on failure (for
// example session_busy) the traces are retained with the session,
// under the host fence.
func (r *Runtime) DeleteIdleSession(ctx context.Context, sessionID string) error {
	if err := r.deleter.DeleteSession(ctx, sessionID); err != nil {
		return err
	}
	r.traces.Clear(sessionID)
	return nil
}

// IsSessionBusy reports whether err is a session_busy outcome: the
// Session has an active Run and cannot be deleted or admitted to
// another Run right now.
func IsSessionBusy(err error) bool {
	var runErr *domain.RunError
	return errors.As(err, &runErr) && runErr.Code == domain.ErrorSessionBusy
}

// WaitTerminal waits for the terminal result of handle. ctx governs
// only the wait: cancelling it returns a context error for the
// interrupted wait and does not cancel the Run. The returned result
// is authoritative, including Failed and Cancelled outcomes.
func WaitTerminal(ctx context.Context, handle axiom.RunHandle) (domain.RunResult, error) {
	return handle.Wait(ctx)
}

// Reconcile inspects the stored Run snapshot and Session snapshot
// after an interrupted wait or an uncertain outcome. It reports the
// actual stored state: callers must check snap.Status (and the
// Session ActiveRunID) rather than inferring an outcome from the
// Wait error. A nonterminal stored snapshot means the Run is still
// in flight or its terminal commit failed; do not admit another Run
// on that Session until the state is terminal.
func (r *Runtime) Reconcile(ctx context.Context, ref domain.RunRef) (domain.RunSnapshot, domain.SessionSnapshot, error) {
	snap, err := r.store.LoadRun(ctx, ref)
	if err != nil {
		return domain.RunSnapshot{}, domain.SessionSnapshot{}, err
	}
	session, err := r.store.LoadSession(ctx, ref.SessionID)
	if err != nil {
		return domain.RunSnapshot{}, domain.SessionSnapshot{}, err
	}
	return snap, session, nil
}
