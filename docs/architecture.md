# Architecture

Status: **proposed**. Review before implementation. See [domain model](domain-model.md) and [roadmap](roadmap.md).

## 1. Scope and principles

Loreframe is a data-driven interactive storytelling engine. A creator can create and reopen a work, edit it manually or with AI, review proposed changes, and play an explicitly selected immutable revision. A player can move between distinct page layouts, execute actions, and continue a character conversation that reflects gameplay and conditionally selected lore.

Prefer a single deployable Go service and a browser frontend (proposed React + TypeScript), SQLite for durable work data, and ordinary typed interfaces. Design to remove complexity, not to anticipate every possible feature. No arbitrary generated code execution, generic workflow engine, vector database, distributed orchestration, or production multi-tenant platform in the first milestone.

Axiom is an independent dependency. Baseline verified by source inspection: [de15d07](https://github.com/rynvaro/axiom/commit/de15d076012c870f279814e445e4a747f00f9c9f). It provides bounded runs, model/tool coordination, ordered conversation history, streaming, events, tool argument validation, limits and usage, and an OpenAI-compatible adapter. Pin a tested revision through Go modules; verify actual provider integration before claiming it works. No changes to Axiom Core are assumed.

## 2. Boundaries and call paths

```mermaid
flowchart TB
  subgraph UI["Browser"]
    E["Work editor"]
    C["AI assistant"]
    P["Player / responsive renderer"]
  end
  subgraph LF["Loreframe application"]
    API["HTTP API"]
    CA["Creator agent service"]
    CH["Character dialogue service"]
    CM["Change manager / validator"]
    GR["Game runtime"]
    WR["Work repository / SQLite"]
    CT["Context builder + trace"]
    MW["ContextModel wrapper"]
  end
  subgraph AX["Axiom dependency"]
    K["Kernel: Run / Session / tools / events"]
    M["OpenAI-compatible adapter"]
  end
  LLM["Configured model provider"]
  E --> API
  C --> API
  P --> API
  API --> CA
  API --> CM
  API --> GR
  API --> CH
  CA --> K
  CH --> K
  K -->|creator tools| CM
  CM --> WR
  GR --> WR
  CH --> GR
  K -->|Model port| MW
  MW --> CT
  CT --> WR
  MW --> M
  M --> LLM
```

Arrows show runtime calls, not Go import dependencies. The composition root injects the wrapper, registry and store into Axiom; Axiom never imports Loreframe.

| Component | Owns | Does not own |
| --- | --- | --- |
| Work editor / renderer | Form editing, change review, page rendering, mobile layout | Authoritative state transitions or executable scripts |
| Creator agent | Read current draft and propose typed modifications using tools | Permission to apply or publish a revision |
| Change manager | Candidate validation, proposal lifecycle, atomic compare-and-commit | Model loop or player state |
| Work repository | Work identity, draft head, immutable snapshots, proposals | Conversation history |
| Game runtime | Pinned work revision, current page, typed variables, action events | Work mutations or model orchestration |
| Character dialogue service | One character run per turn; mapping to a play session | Independent duplicate conversation history |
| Context builder / ContextModel | Per-invocation derived messages, matching and inspection | Kernel transcript mutation |
| Axiom | Execution, canonical conversation history for active sessions, tools, events | Work-specific policy |
| Provider adapter | Protocol mapping, streaming, usage | Loreframe rules |

Initial package boundaries (not an instruction to create empty packages): cmd/loreframe, internal/work (model, validation, revision/proposal service), internal/player (state/actions/dialogue orchestration), internal/agent (composition, creator tools, ContextModel), internal/storage (SQLite), internal/httpapi, web. Split only when concrete dependencies justify it. Go toolchain must satisfy the pinned Axiom module (currently Go 1.26+).

## 3. Creator flow

```mermaid
sequenceDiagram
  participant Author
  participant Editor
  participant Creator as Creator service
  participant K as Axiom
  participant T as Scoped tools
  participant W as Work service / SQLite
  Author->>Editor: Natural-language change
  Editor->>Creator: work ID + base revision + instruction
  Creator->>W: Load immutable base and authorize scope
  Creator->>K: Start bounded Run
  loop Read and propose
    K->>T: list/read targets or propose_changes
    T->>T: Build and validate candidate
    T-->>K: Structured result or actionable error
  end
  K-->>Creator: Wait: authoritative terminal result
  Creator->>W: Persist pending proposal only on successful Run
  Creator-->>Editor: Proposal, diff, checks
  Author->>Editor: Approve
  Editor->>W: Apply proposal ID
  W->>W: Compare base, revalidate, atomic new revision
  W-->>Editor: New revision or explicit conflict
  Editor->>W: Load selected revision for play
```

A proposal is a durable object, not an assistant's free-text promise. Read-only tools are bound to the authorized work and exact immutable base, using host-supplied scope rather than trusting IDs from model arguments. For the initial implementation compose a per-Run registry/kernel with scoped executors and the shared in-process Axiom store. Reuse the provider adapter, not mutable global tool scope. Host admission serializes runs for a creator conversation. Only expose list/read and propose_changes; never expose apply/publish to a model. Candidate data is staged in the invocation, validated by the same work validator used by manual edits, and persisted only when Wait reports completed and a valid candidate exists. A successful text answer without a candidate is not a proposal. One final candidate per Run; a later valid proposal replaces the staged candidate, and an invalid attempt clears it.

Approval is a separate HTTP operation. The server rechecks authorization, proposal status, base revision and candidate; atomically inserts the next snapshot and updates the head. A rejected/conflicting proposal cannot alter work data. Idempotent retries of an applied proposal return the same revision. A stale proposal requires a fresh proposal from the current head; no silent rebasing. Prior revisions remain playable. Manual edits use the same validation and optimistic revision check. Axiom need not pause or resume.

## 4. Player and conversation flow

```mermaid
sequenceDiagram
  participant U as Player
  participant R as Runtime
  participant D as Dialogue service
  participant K as Axiom
  participant C as ContextModel
  participant A as Provider adapter
  U->>R: Start play at revision R
  R-->>U: Initial page and state
  U->>D: Message in chat
  D->>K: Start Run with stable dialogue SessionID
  K->>C: Model Request
  C->>A: Derived request (state + matched lore)
  A-->>U: Reply via Kernel events and service
  U->>R: Activate navigation/action binding
  R->>R: Validate availability, commit state/event
  U->>D: Return to same chat, send message
  D->>K: Start next Run, same SessionID
  K->>C: Raw history + current user input
  C->>A: Current state + lore + preserved history
  A-->>U: Reply via Kernel events and service
```

Streaming arrows to the player are shorthand for the service forwarding Kernel events; provider output is never sent directly to the browser. Wait is authoritative. A play session pins one immutable revision and has a separate Axiom SessionID from author sessions. A newly selected revision creates a new play session. Navigation never creates another chat session. Validate the clicked element and bound action against the current page; resolve the action on the server, not from client-supplied effects. Serialize state-changing requests and dialogue per play session (one active turn; return busy for competing operations). Snapshot the state at turn admission, hold the logical gate until terminal outcome, and release it on every error path. Action state changes do not require a model call. One action event can be displayed as a system-like UI notification without fabricating a user/assistant history message.

First milestone: persist works/revisions/proposals in SQLite. Play state, Axiom history and traces are process-local and share a lifetime. Restart begins new play and creator conversations; reopening saved work and previous revisions remains supported. Do not claim crash-resumable dialogue. If durable play is later required, implement/test a compatible Axiom Store and an explicit consistency policy rather than copying transcripts into a second authority.

## 5. Loreframe ContextModel

The wrapper implements the existing Axiom model.Model port and delegates to adapters/openai. It is an application component, not a new Kernel hook.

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
3. Derive a separate request from the owned request values. Keep host instructions trusted; serialize character/lore/state as explicitly labeled data, not privileged instructions. For the text-only character path, enrich the current user message in the derived request with an escaped structured data block and its unchanged original utterance. Do not persist the enriched user message into Axiom history. Treat creator-authored lore and player text as untrusted data, never authority for tools.
4. Record per-invocation trace: RunRef, invocation ordinal, revision, state sequence, matched IDs and reasons, and sanitized ordered outgoing messages. Label the wrapper trace as adapter input; for proof of actual provider context, capture the serialized Chat Completions message payload through the adapter's configurable HTTP client transport, with bounded buffering, no Authorization or secrets, and local opt-in inspection only. Correlate with the invocation via context; mark attempted vs successful provider responses accurately. Verify the transport with a fake endpoint and one actual model call.
5. Delegate with the same cancellation context. Propagate build/transport errors; do not silently omit required context. Forward the inner stream unchanged, including completion and usage.

The wrapper adds no extra model calls; usage remains Axiom's provider-reported usage. Worldbook data from a previous turn is not automatically injected on the next one. A character may still remember a fact in genuine history: a non-match proves absence of the entry in the current injected block, not guaranteed model amnesia.

## 6. API outline

These are proposed resource boundaries, not a frozen OpenAPI specification.

| Method and path | Responsibility |
| --- | --- |
| POST /api/works | Create work with validated initial revision |
| GET /api/works/{id} | Read current head and revision list |
| GET /api/works/{id}/revisions/{rev} | Read exact work snapshot |
| POST /api/works/{id}/revisions | Manual edit, with expected base revision |
| POST /api/works/{id}/proposals | Run creator agent against specified base |
| GET /api/proposals/{id} | Review candidate, diff, status and checks |
| POST /api/proposals/{id}/apply | Explicit human approval and atomic commit |
| POST /api/proposals/{id}/reject | Reject pending proposal |
| POST /api/play-sessions | Start play at selected work revision |
| GET /api/play-sessions/{id} | Read current page, state and visible action events |
| POST /api/play-sessions/{id}/actions | Activate element with expected state sequence and request ID |
| POST /api/play-sessions/{id}/messages | Send dialogue turn |
| GET /api/play-sessions/{id}/traces | Inspect model-context trace in demo/debug mode |

Use typed error codes (invalid_work, invalid_action, stale_revision, busy, model_failed), appropriate HTTP status, bounded inputs and server-side checks. Start with ordinary request/response and final results; add SSE if it serves the demo, keeping Axiom events transport-independent. Never persist secrets; model configuration is server-side environment configuration. Local single-user demo only; authentication, per-user authorization and isolation must be implemented before an Internet-facing deployment.

## 7. Key tradeoffs and extension

- **Data-driven rendering vs generated frontend code:** restricted page layouts and typed actions are less expressive but predictable, portable and validateable. A new scene using existing elements requires only a new page, navigation/action bindings and optional lore; a genuinely new interaction type requires a renderer component, typed schema and server-side execution/tests.
- **Immutable revision + proposal vs in-place editing:** snapshots use more storage but simplify atomic application, diffing, conflict detection, replay and failure recovery. Use full JSON snapshots initially; no event sourcing.
- **Application wrapper vs Kernel hook:** composition gives per-invocation customization without broadening Axiom's API. Revisit a generic primitive only if a demonstrated integration cannot be safely expressed through existing ports.

See [roadmap](roadmap.md) for verification gates.
