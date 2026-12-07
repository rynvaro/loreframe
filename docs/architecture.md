# Architecture

Status: **accepted design baseline (PR #1), with subsequent implemented product refinements**. This document preserves the original architectural contracts and historical milestone details; see the [current architecture and evaluation guide](evaluation-guide.md) and [roadmap](roadmap.md) for the December 2026 implementation and remaining verification gates.

## 1. Scope and principles

Loreframe is a data-driven interactive storytelling engine. A creator can create and reopen a work, edit it manually or with AI, review proposed changes, and play an explicitly selected immutable revision. A player can move between distinct page layouts, execute actions, and continue a character conversation that reflects gameplay and conditionally selected lore.

Prefer a single deployable Go service and a browser frontend (proposed React + TypeScript), SQLite for durable work data, and ordinary typed interfaces. Design to remove complexity, not to anticipate every possible feature. No arbitrary generated code execution, generic workflow engine, vector database, distributed orchestration, or production multi-tenant platform in the first milestone.

Axiom is an independent dependency. Baseline verified by source inspection: [effbb06](https://github.com/rynvaro/axiom/commit/effbb069c3230f452343f293394d84ca0722e28d). It provides bounded runs, model/tool coordination, ordered conversation history, streaming, events, tool argument validation, limits and usage, optional SessionDeleter, explicit PublicError, and an OpenAI-compatible adapter supporting retained failure notices. Combined-main regression and Loreframe/provider integration are not yet verified. T01 pins and resolves the Go module revision; T06 verifies the combined regression and provider compatibility and records the verified pin. This does not block the independent work-definition/repository milestone. No changes to Axiom Core are assumed.

## Architecture overview

![Loreframe architecture overview](assets/diagrams/overview.svg)

The overview presents the main runtime call path and ownership boundaries. The detailed diagram below expands the business services, storage access, and scoped tools. The ContextModel wrapper is owned by Loreframe even though it is invoked through Axiom's model port.

## 2. Boundaries and call paths

![Loreframe architecture](assets/diagrams/architecture.svg)

Arrows show runtime calls, not Go import dependencies. The composition root injects the wrapper, registry and store into Axiom; Axiom never imports Loreframe.

| Component | Owns | Does not own |
| --- | --- | --- |
| Work editor / renderer | Form editing, change review, shared page rendering, mobile layout | Authoritative conditions, state transitions or executable scripts |
| Creator agent | Read the pinned saved revision and propose typed modifications using tools | Permission to apply or publish a revision |
| Change manager | Candidate validation, proposal lifecycle, atomic compare-and-commit | Model loop or player state |
| Work repository | Work identity, saved head, immutable snapshots, proposals | Conversation history |
| Game runtime | Pinned work revision, current page, typed variables, action events, authoritative PageView projection | Work mutations or model orchestration |
| Character dialogue service | One character run per turn; mapping to a play session | Independent duplicate conversation history |
| Context builder / ContextModel | Per-invocation derived messages, matching and inspection | Kernel transcript mutation |
| Axiom | Execution, canonical conversation history for active sessions, tools, events | Work-specific policy |
| Provider adapter | Protocol mapping, streaming, usage | Loreframe rules |

Initial package boundaries (not an instruction to create empty packages): cmd/loreframe, internal/work (model, validation, revision/proposal service), internal/player (state/actions/dialogue orchestration), internal/agent (composition, creator tools, ContextModel), internal/storage (SQLite), internal/assets (approved catalog resolver), internal/httpapi, web. See [D8 implementation plan](design/implementation-plan.md#2-recommended-engineering-directory) for the recommended full directory tree and ownership rules. Split only when concrete dependencies justify it. Go toolchain must satisfy the pinned Axiom module (currently Go 1.26+).

The [renderer design](design/renderer.md) specifies static layout/component registries, server-side visibility and enabled projection, normalized scene geometry, immutable asset references and shared editor/player presentation. PageView is a derived response, not persisted state. The player sends element activation intents and does not receive executable effects or duplicate domain condition rules.

### Frontend evolution (D9/D10 historical design)

The T12/T13 implementation is merged. [D10 frontend architecture](design/frontend-architecture.md) proposes a behavior-preserving T16 refactor: shared API boundary, one editor head coordinator, independent creator and play-entry lifecycle, and presentation-only forms. Preserve the existing PlayerController, feed and renderer. [D9 product UI](design/product-ui.md) follows in T15: one React application with independent player gallery and Studio, shared theme/localization, and explicit controller lifetime. PR #46 accepted these designs; T16 and initial T15 slices were subsequently merged. The current product map and asset/draft refinements are linked in the evaluation guide. No Go package or Axiom boundary changes were assumed by the original D9/D10 proposal.

![Proposed frontend ownership](assets/frontend-architecture.svg)

## 3. Creator flow

See [work editor design](design/work-editor.md) for resource editing, browser-local edit buffer, typed operations, shared candidate validation, structured diff, approval and preview. Saved head is the current editable revision; there is no independent durable draft or publication system. AI editing and proposal application require resolving unsaved manual edits first.

![Creator editing and approval flow](assets/diagrams/creator-flow.svg)

A proposal is a durable object, not an assistant's free-text promise. Read-only tools are bound to the authorized work and exact immutable base, using host-supplied scope rather than trusting IDs from model arguments. Construct a fresh Kernel for each Run: NewKernel binds the invocation-specific ContextModel, registry and shared in-process Axiom Store at construction. Do not swap bindings on a live Kernel. Creator Runs receive scoped executors for exactly list_resources, read_resource and propose_changes; reuse the provider adapter, not mutable global tool scope. Never expose apply/publish to a model. Loreframe's host gate serializes complete creator operations through admission, terminal reconciliation and proposal persistence; Axiom's Store reservation independently excludes overlapping Runs on one Session. The host gate also protects player actions against dialogue. Neither gate replaces the other. Candidate data is staged in the invocation, validated by the same work validator used by manual edits, and persisted only when Wait reports completed and a valid candidate exists. A successful text answer without a candidate is not a proposal. Start each Run with empty staging; each executed proposal attempt clears/replaces staging. Only the last call in the completed terminal transcript can authorize persistence of its exact staged candidate, including when a schema rejection bypasses execution. Use PublicError for safe rejected proposals. Verify the last propose_changes call and its correlated successful result in the terminal transcript, including schema rejection before executor entry. See [AI integration design](design/ai-integration.md).

Approval is a separate HTTP operation. The server rechecks host scope, proposal status, base revision and candidate; atomically inserts the next snapshot, updates the head and marks the proposal applied. A rejected/conflicting proposal cannot alter work data. Idempotent retries of an applied proposal return the same revision. A stale proposal requires a fresh proposal from the current head; no silent rebasing. Prior revisions remain playable. Manual edits use the same validation and optimistic revision check. Axiom need not pause or resume.

## 4. Player and conversation flow

![Player and conversation flow](assets/diagrams/player-flow.svg)

Streaming arrows to the player are shorthand for the service forwarding Kernel events; provider output is never sent directly to the browser. Wait is authoritative. A play session pins one immutable revision and has a separate Axiom SessionID from author sessions. A newly selected revision creates a new play session. Navigation never creates another chat session. Validate the clicked element, its visibility condition and bound action against the current page and authoritative play state; resolve the action on the server, not from client-supplied effects. Serialize state-changing requests and dialogue per play session (one active turn; return busy for competing operations). Snapshot the state at turn admission and hold the logical gate until actual terminal reconciliation. Release it on safe completion/error paths; if terminal status or committed history cannot be reconciled, fence the conversation rather than admitting another Run. Action state changes do not require a model call. One action event can be displayed as a system-like UI notification without fabricating a user/assistant history message.

See [player runtime design](design/player-runtime.md) for lifecycle, atomic action execution, idempotency-before-state-check, per-session gate, bounded resources and terminal dialogue reconciliation. A short-lived mutex protects shared data; the logical gate, not the mutex, spans model I/O.

First milestone: persist works/revisions/proposals in SQLite. Play state, Axiom history and traces are process-local and share a lifetime. Reuse one application-level memory Store with fresh independent SessionIDs; fence admission and reconcile terminal outcomes before using optional SessionDeleter. Host owns TTL and capacity, not the Kernel. Restart begins new play and creator conversations; reopening saved work and previous revisions remains supported. Do not claim crash-resumable dialogue. If durable play is later required, implement/test a compatible Axiom Store and an explicit consistency policy rather than copying transcripts into a second authority.

## 5. Loreframe ContextModel

The wrapper implements the existing Axiom model.Model port and delegates to adapters/openai. It is an application component, not a new Kernel hook. Character Runs use AllowedTools=[] (no tools) and a non-nil empty registry, which may be shared as immutable. Both agents explicitly choose FailureHistoryIsolate for business reasons: failed/cancelled Runs publish no partial history or retained failure notices; failed tool results within a completed Run may be committed. Retain is not required. Preserve all request fields and identities transparently, including FailureNotices if supplied in a compatibility test; the adapter owns their wire annotation, not the normal Loreframe Isolate flow. See [D6 AI integration](design/ai-integration.md).

```go
// Illustrative shape; not implemented API.
type ContextModel struct {
    Inner   model.Model
    Builder *ContextBuilder
}

func (m *ContextModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
    derived, err := m.Builder.Build(ctx, req)
    if err != nil {
        return nil, err
    }
    return m.Inner.Stream(ctx, derived)
}
```

Bind an immutable per-turn context snapshot (play ID, work revision, state/event sequence, raw input) at the application composition boundary. Creator calls may pass through without player lore. For each character invocation:

1. Preserve Ref, model selection, tool definitions, failure notices, original message order and complete tool-call/result groups. No history compression in v0.1.
2. Read the pinned role and current state from the snapshot. Match enabled worldbook entries against the actual current user input and declared conditions; sort deterministically. Never match on previously injected text.
3. Derive a separate request from the owned request values. Keep host instructions trusted; serialize character/opening/lore/state/selected committed action events as explicitly labeled data, not privileged instructions. For the text-only character path, enrich the current user message in the derived request with an escaped structured data block and its unchanged original utterance. Do not persist the enriched user message into Axiom history. Treat creator-authored lore and player text as untrusted data, never authority for tools.
4. Record per-invocation trace: RunRef, invocation ordinal, revision, state sequence, matched IDs and reasons, and sanitized ordered outgoing messages. Label the wrapper trace as adapter input; for proof of actual provider context, capture the serialized outgoing Chat Completions request messages (not the SSE response body) through the adapter's configurable HTTP client transport. Use bounded copying or bounded read and restoration without changing the request bytes or consuming the response stream. Store no Authorization headers or credentials; redact only the inspection copy. Correlate RunRef and invocation ordinal via request context; mark attempted vs successful provider responses accurately. This is local opt-in inspection only. Verify the transport with a fake endpoint and one actual model call.
5. Delegate with the same cancellation context. Propagate build/transport errors; retain safe typed context-build diagnostics in per-Run application outcome state independent of debug tracing. Cancellation/timeout and actual terminal reconciliation take precedence; do not silently omit required context. Forward the inner stream unchanged, including completion and usage.

The wrapper adds no extra model calls; usage remains Axiom's provider-reported usage. Worldbook data from a previous turn is not automatically injected on the next one. A character may still remember a fact in genuine history: a non-match proves absence of the entry in the current injected block, not guaranteed model amnesia.

## 6. API and persistence

See [D7 persistence and API design](design/persistence-api.md) for the authoritative schema, transactions, retry semantics, resource limits, typed DTOs and HTTP routes. The creator session message route can return a reply without a proposal; explicit approval is separate. SQLite holds immutable work snapshots and proposals; active session state remains process-local. Assets use immutable approved catalog IDs. Default same-origin loopback service, not a public multi-tenant deployment.

| Method | Path | Responsibility |
| --- | --- | --- |
| GET | /api/works | Paginated work summaries |
| POST | /api/works | Create valid chat-only work |
| GET | /api/works/{id} | Work/head metadata |
| GET | /api/works/{id}/revisions | Revision summaries |
| GET | /api/works/{id}/revisions/{rev} | Exact authored snapshot |
| POST | /api/works/{id}/revisions | Manual save |
| POST | /api/works/{id}/restore | Restore snapshot as new head |
| POST | /api/works/{id}/preview | Project saved/manual/proposal candidate without writes |
| GET | /api/works/{id}/proposals | Durable proposal summaries |
| POST | /api/works/{id}/creator-sessions | Create work-scoped creator conversation |
| GET | /api/creator-sessions/{id} | Active conversation, committed history and outcomes |
| POST | /api/creator-sessions/{id}/messages | Creator instruction against saved base |
| DELETE | /api/creator-sessions/{id} | Close/fence and clean up |
| GET | /api/proposals/{id} | Inspect exact candidate and diff |
| POST | /api/proposals/{id}/apply | Explicit approval |
| POST | /api/proposals/{id}/reject | Explicit rejection |
| POST | /api/play-sessions | Start exact work revision |
| GET | /api/play-sessions/{id} | Committed PageView, history, feedback and busy state |
| POST | /api/play-sessions/{id}/actions | Activate bound element |
| POST | /api/play-sessions/{id}/messages | Character turn |
| GET | /api/play-sessions/{id}/traces | Local opt-in trace inspection |
| DELETE | /api/play-sessions/{id} | Close/fence and clean up |
| GET | /api/capabilities | Shared domain capability descriptors |
| GET | /api/assets | Approved catalog metadata |
| GET | /api/assets/{id} | Approved immutable image bytes |
| GET | /healthz | Local service health |

## 7. Key tradeoffs and extension

- **Data-driven rendering vs generated frontend code:** restricted page layouts and typed actions are less expressive but predictable, portable and validateable. A new scene using existing elements requires only a new page, navigation/action bindings and optional lore; a new component kind requires a renderer implementation, a typed specification and validation/tests; a new effect kind requires server-side execution and validation/tests. Component specifications are Loreframe capability data, not Axiom tool types. Simple visibility bindings share the domain condition model.
- **Immutable revision + proposal vs in-place editing:** snapshots use more storage but simplify atomic application, diffing, conflict detection, replay and failure recovery. Use full JSON snapshots initially; no event sourcing.
- **Application wrapper vs Kernel hook:** composition gives per-invocation customization without broadening Axiom's API. Revisit a generic primitive only if a demonstrated integration cannot be safely expressed through existing ports.

See [roadmap](roadmap.md) for verification gates.
