# Player runtime design

Status: **D4 accepted design baseline (PR #1)**. Refines FR-05, FR-06, NFR-02/07 and AC-01/02/03/06 in [requirements](../requirements.md). Builds on the [domain model](../domain-model.md) and [renderer design](renderer.md). Intended behavior, not an implementation claim.

## 1. Responsibilities

![Player runtime architecture](../assets/diagrams/player-runtime.svg)

The player service coordinates session lifecycle, admission, action execution, state, committed events and dialogue. The work domain owns definitions, validation and the shared condition evaluator. The work repository supplies immutable revisions. The runtime owns mutable gameplay facts. Axiom owns canonical dialogue history and generic run execution. The PageView builder derives presentation; it is not a second state store. HTTP and browser controllers are outside the execution logic.

Use a modular Go service, not independent microservices. Keep the action executor independent of model providers. No game-state mutation by LLM output, client-submitted effects or editor requests.

## 2. Session lifecycle and state

Start play by loading an exact work/revision pair, verifying ownership and schema compatibility, pinning its immutable definition and stable assets, initializing currentPageId from entryPageId and typed variables from defaults, assigning a unique play ID and dedicated Axiom dialogue session identity, and initializing stateSequence to zero and empty events/idempotency records. Publish the session only after initialization succeeds. Axiom session allocation may be lazy if its contract requires it, but the mapping must remain stable.

A PlaySession is independent of all other play sessions and creator conversations. Navigation does not recreate the session or dialogue identity. A newly selected revision or restart of play creates a new session with fresh defaults. The latest work head never changes an active session.

GameState is the logical view of currentPageId, variable values and stateSequence within PlaySession. It is authoritative; action events record what happened but are not used to reconstruct state. Dialogue does not implicitly alter gameplay facts.

Lifecycle: initialization → active → closed or expired. Initialization is not a durable state. Support explicit end and configurable idle expiration; reject operations after closing/expiration and do not expire an active operation as idle. Admission and reclamation must be synchronized. Bound session count, action count, event/result bytes, turn count and trace/history resource use; return clear capacity errors rather than silently dropping required idempotency data. The runtime, history and traces remain process-local in this version; restart invalidates live sessions but not saved works.

Explicit close while an operation is active returns busy without changing admission, so the caller can retry; idle expiration never closes an active operation. When idle, atomically fence admission and invoke the shared Axiom Store's optional SessionDeleter (supported by the pinned memory Store), after verifying terminal outcomes are reconciled. Use fresh non-reused session identities. On session_busy or other cleanup failure keep admission closed and retain a cleanup record; no force deletion or reopening. Release Loreframe state, event, idempotency and trace references after successful cleanup. See [D6 AI integration](ai-integration.md). A fenced cleanup failure remains unavailable to new operations; retry cleanup only. D7 distinguishes session_closed during cleanup from outcome_unavailable when an admitted operation has not been safely reconciled.

## 3. Action activation and execution

The client submits pageId, elementId, expectedStateSequence and requestId in the play-session scope. The client cannot choose the action binding or effects. Use the following order:

1. Resolve an active session and acquire its exclusive logical operation gate; competing operations return busy.
2. Check the session-scoped request record shared by actions and dialogue. An identical completed request replays its recorded outcome; a reused ID with different operation kind or normalized request fields returns idempotency_conflict. This check precedes current page/state preconditions. Bound record capacity, including recorded failures; a competing in-flight operation may return busy before this check.
3. Validate expectedStateSequence, current page, element existence and interactive kind, visibility, action reference and action condition against the pinned definition and authoritative state.
4. Check resource limits; copy the mutable state and stage notifications and event data. Apply effects in authored order to the temporary state.
5. If any step fails, discard all staged state, events and notifications. No success record or sequence increment.
6. On success, atomically publish the new state, one ActionEvent and the committed request/result record under the session lock. Increment stateSequence exactly once. The derived response must be based on that committed snapshot.
7. Return the result and authoritative PageView from the corresponding snapshot. Release the gate on every completed path. If response delivery fails after commit, the same request ID recovers the result.

Use a simple typed executor for the three effects:

| Effect | Input | Semantics |
| --- | --- | --- |
| set | variable, value | Assign a declared value of the correct type in temporary state. |
| navigate | pageId | Set the current page to an existing page in the pinned revision. |
| notify | text | Stage player-visible feedback; never send it before commit. |

Conditions are evaluated on admission, not re-evaluated midway through a single authored action. Effects run sequentially against the staged state. No external irreversible effects, distributed transactions, generic workflow engine or plugin framework. Runtime checks complement work validation. Build/validate the staged result before committing where possible; if projection or transport fails after commit, report/reconcile the committed result, never claim rollback or execute again.

## 4. Sequence and idempotency

StateSequence is a nonnegative per-session monotonic counter. Increment once for every successful action, including notify-only or no-op assignments; failed actions do not increment. Character dialogue does not modify GameState and does not increment StateSequence. Keep dialogue order in Axiom history, not this counter.

RequestID addresses retry identity, while expectedStateSequence addresses stale state. The committed record retains the canonical request fields and immutable result (including original sequence/event and view or sufficient snapshot to reproduce it). Same ID/same payload returns the original result even when current state has advanced; same ID/different payload conflicts. Do not silently evict successful IDs while the session remains usable; bound capacity instead. Do not cache transient failures as successful execution. Non-admitted busy/capacity responses are retryable with the same ID; once an operation is admitted and assigned a request record, retain its terminal outcome (including confirmed failure). An intentional retry of a confirmed failed operation uses a new ID. Replays never re-execute an admitted operation with an uncertain outcome. The browser must not replace newer views with replayed older sequences; reconcile current view after stale/busy responses or uncertain delivery.

For example, request A with expected sequence 5 commits sequence 6. Retrying A with the same ID and payload replays sequence 6. A new request B with expected sequence 5 is stale after A commits (or busy while A is active). No duplicate state or event changes occur.

## 5. Events and feedback

An ActionEvent records a successful action with playSessionId, sequence, source pageId, elementId, actionId, requestId, before/after page identity, variable changes, ordered notifications and optional timestamp for diagnostics. The event sequence is the committed StateSequence. A successful action generates exactly one event; multiple notify effects are ordered within it. Failed actions do not create successful events.

Events are used for player feedback, context construction and inspection. They are not event sourcing, and notifications are not fabricated user/assistant messages in the Axiom transcript. The player controller can display feedback across navigation using stable event identities; deduplicate repeated results. Preserve a consistent presentation order for dialogue and action notifications by associating committed events with dialogue boundaries (references/order metadata, not a duplicate transcript). [D6 AI integration](ai-integration.md) specifies the concrete history correlation contract using supported Axiom interfaces.

## 6. Concurrent operation admission

Use one logical gate per play session for actions and character dialogue turns. Independent sessions can progress concurrently. Use short-lived mutexes to protect the session registry and per-session mutable data/admission; do not hold a data mutex across model network I/O. Snapshot read data under the appropriate lock; no mutable maps/slices escape.

An admitted operation owns a gate token until completion. A competing action or dialogue returns busy rather than creating an unbounded queue. Session closure/expiration cannot race with admission or free state while an operation is active. Read-only inspection returns a coherent committed snapshot and may indicate busy. Never expose an uncommitted temporary state. A global capacity limit may bound total concurrent model calls without serializing all sessions.

Use cancellation and bounded deadlines. Release the gate on error, cancellation and timeout only once the underlying admitted operation is known to have terminated. Client disconnect alone is not proof that an Axiom run is terminal. Reconcile cancellation and terminal state using actual Axiom semantics. No new run is admitted on the same dialogue identity while the old run may still commit.

## 7. Character dialogue boundary

Only chat layouts admit player messages in this version. Resolve the dialogue character from the pinned work and validate input, page and session at admission. Acquire the same exclusive gate as actions, then capture an immutable TurnSnapshot: playSessionId, work/revision identity, characterId, currentPageId, stateSequence, copied typed values, relevant committed action events or bounded event snapshot, and raw input. Axiom SessionID is supplied by the host, not the model or arbitrary client input.

The dialogue service invokes Axiom using this snapshot; the Loreframe-owned ContextModel enriches the model request with authored character/opening data, gameplay facts, relevant event data and matched worldbook entries without mutating canonical history. [D6 AI integration](ai-integration.md) defines context formatting, selection, provider inspection and Axiom integration; use explicit Isolate and reconcile actual committed history. Use the same immutable snapshot across model invocations for the admitted turn.

Wait/terminal results are authoritative. Reconcile the committed history before returning success or failure; do not assume a failed run committed nothing. Streaming, if implemented, is provisional until the terminal result. Do not fabricate a reply or blindly retry a failed/uncertain dialogue request. [D6](ai-integration.md) and [D7](persistence-api.md) define message correlation, retry and expectedStateSequence checks; check committed outcomes before mutable preconditions. On a model error, preserve previously committed gameplay actions and state. Only release the logical gate when it is safe for the next operation.

The character path does not expose gameplay mutation tools. The model can mention facts but cannot set variables by speaking. Future natural-language gameplay can invoke the same validated runtime action boundary, without implementing that feature now.

## 8. Errors and API boundary

Use typed runtime errors: revision_not_found, session_not_found, session_expired (when distinguishable), session_closed, cleanup_failed, outcome_unavailable, invalid_element, invalid_action, action_not_allowed, stale_state, idempotency_conflict, busy, execution_failed, model_failed and capacity_exceeded. Closed/expired sessions must not be resurrected by retries; if no tombstone is retained, session_not_found is sufficient. No partial writes on rejected actions. Expose clear diagnostics, not internal stacks or secrets. [D7 persistence and API](persistence-api.md) defines HTTP status/envelopes and resource limits.

The player API creates/reads/closes sessions, activates elements, sends dialogue and inspects context in local debug mode. Renderer receives PageView and feedback; it does not execute gameplay rules.

## 9. Implementation organization

Illustrative internal/player files: session.go, service.go, state.go, action.go, effects.go, event.go, view.go, dialogue.go, errors.go. Keep domain types and conditions in internal/work, model composition and provider adapters in internal/agent, API in internal/httpapi. Use narrow application ports where necessary to avoid dependency cycles; do not create empty packages or general-purpose infrastructure.

## 10. Verification

| ID | Acceptance check |
| --- | --- |
| P-01 | Start at exact revision with correct entry page and defaults. |
| P-02 | Independent session state/history/IDs are isolated. |
| P-03 | A later work revision does not affect active play. |
| P-04 | Set, navigate and notify execute in authored order. |
| P-05 | A failed effect leaves state, sequence, events and notifications unchanged. |
| P-06 | Button and hotspot trigger the same action semantics. |
| P-07 | Reject hidden, disabled, wrong-page and noninteractive elements. |
| P-08 | Reject stale state without changes. |
| P-09 | Retry after commit/response loss replays the original result before checking stale state. |
| P-10 | Conflicting reuse of an ID is rejected. |
| P-11 | Competing operations in one session return busy, with no races or leaks. |
| P-12 | Independent sessions can progress concurrently. |
| P-13 | Error, cancellation and timeout release admission only after terminal reconciliation. |
| P-14 | Navigation preserves dialogue identity and committed history. |
| P-15 | The next admitted model turn uses an immutable snapshot of committed gameplay. |
| P-16 | Model failure does not roll back prior actions; actual history is reconciled. |
| P-17 | Close/expiry/capacity policy reclaims resources safely and does not expire active operations. |

Test deterministic runtime logic without a model, including fault injection and Go race tests. Test dialogue admission with a fake dialogue service and actual Axiom integration later. Verify browser action feedback and stale/replay reconciliation. Run the real-model acceptance sequence after D6 implementation.

## 11. Deferred details

D6 defines Axiom lifecycle, history correlation, message retry and provider behavior; integration remains to be verified. D7 defines HTTP contracts, explicit configurable resource bounds and persistence/asset serving. Durable play, multi-character control, autonomous NPC actions, arbitrary effects and distributed concurrency are not part of this release.
