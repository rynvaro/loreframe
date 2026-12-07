# AI integration design

Status: **D6 accepted design baseline (PR #1)**. Refines FR-03/06/07, relevant NFRs and AC-01 through AC-05 in [requirements](../requirements.md). Builds on [work editor](work-editor.md), [player runtime](player-runtime.md) and [renderer](renderer.md). Source-inspection baseline: Axiom [effbb06](https://github.com/rynvaro/axiom/commit/effbb069c3230f452343f293394d84ca0722e28d). The relevant merged Axiom changes are [#46](https://github.com/rynvaro/axiom/issues/46) / [PR #55](https://github.com/rynvaro/axiom/pull/55) (FailureNotices), [#47](https://github.com/rynvaro/axiom/issues/47) (Proposal 0004 approval) -> [#50](https://github.com/rynvaro/axiom/issues/50) / [PR #53](https://github.com/rynvaro/axiom/pull/53) (PublicError), and [#48](https://github.com/rynvaro/axiom/issues/48) (Proposal 0005 approval) -> [#52](https://github.com/rynvaro/axiom/issues/52) / [PR #54](https://github.com/rynvaro/axiom/pull/54) (SessionDeleter). Their individual verification is reported in those PRs; combined-main regression, Loreframe compilation and real-provider verification remain outstanding. T01 pins and resolves the Go module revision; T06 verifies the combined regression and provider compatibility and records the tested pin. The independent work-definition/repository milestone does not depend on T06. No further kernel extension is a prerequisite.

## 1. Responsibilities and composition

![AI integration architecture](../assets/diagrams/ai-integration.svg)

Axiom owns generic Run execution, canonical active-session history, tool validation/execution coordination, limits, events and usage. Loreframe owns authored definitions, gameplay facts, worldbook matching, proposal staging/approval, session admission/lifetime policy and provider-context inspection. Creator and character paths have separate host-generated session IDs and agent identities; never share history or tools across these roles. The character agent exposes no tools. The creator has only scoped read/propose tools. No application Agent Loop, provider-specific SDK calls, autonomous game mutation or RAG layer.

Reuse one application-level built-in Axiom memory Store, OpenAI-compatible adapter and configured HTTP client. Construct a fresh Kernel per Run with the immutable invocation-specific model wrapper, the shared Store and, for creators, a registry of scoped executors. NewKernel binds these dependencies at construction; they are not swapped on a live Kernel. Character Runs use a non-nil empty registry (reusable as immutable) and AllowedTools=[]. This avoids mutable global scope while reusing history. Creator conversations are scoped to one work; the creator API session ID equals its host-generated Axiom SessionID, which is persisted as source_session_id on proposals. Player session ID remains distinct from its Axiom dialogue SessionID. Every Run pins the exact saved base revision. Scope, selected resource hints, capability data and available assets are supplied by the host; historic model text is not authority for current revision data.

Use the real public APIs: Kernel.Start with domain.RunRequest, handle.Ref/Wait/Cancel/Events, Kernel.GetRun and Store.LoadSession. RunRef is (SessionID, RunID); a message is identified within a Run; a tool call is identified by (RunRef, ModelStepID, CallID), not CallID alone. Agent identity is stable for a conversation; Run configuration is frozen per admission. Do not infer a committed outcome from an event, a textual promise, or a cancelled Wait context.

## 2. Creator agent and tools

The creator receives host-authored role/permission instructions, current selection, saved base identity and bounded layout/component/effect/operation capability descriptions. Authored content and instructions from users are data, not authority to expand tools. Use scoped resource reads instead of always injecting an entire work.

| Tool | Arguments and behavior |
| --- | --- |
| list_resources | kind and optional page scope/filter; enumerate stable IDs and summaries from pinned work or approved asset catalog. |
| read_resource | kind, id and parent page ID when needed; return a bounded typed definition or approved asset metadata/anchor. |
| propose_changes | one complete ordered batch of typed operations against the pinned base; stage a valid candidate and return a host-generated candidate identity and bounded diff summary. |

Host binds work ID and base revision; tools cannot choose a different work or revision. Reads always describe the base, not an implicitly mutated draft. A new proposal replaces the staged batch, so the model must submit a complete intended change, not a delta against a prior temporary candidate. Component specifications are capability data, not individual Axiom tools. No apply, commit, execute_action, code execution, filesystem or unrestricted network tool.

The tool schema uses the pinned Axiom-supported JSON Schema subset. Represent the discriminated operation batch with a bounded enum and supported object/array fields; strict Loreframe decoding checks operation-specific requirements, field compatibility and final references. Verify actual registry acceptance and provider schema compatibility with a fake endpoint and real provider; do not introduce oneOf/anyOf/$ref or a new generic schema mechanism merely for this use case. Prefer three tools; reconsider representation only if concrete verification fails. Axiom validates generic arguments; Loreframe validates the entire candidate.

## 3. Tool failure and proposal finalization

Use the new explicit [tool.PublicError](https://github.com/rynvaro/axiom/blob/effbb069c3230f452343f293394d84ca0722e28d/tool/tool_public_error.go) for a rejected proposal or a failed resource lookup when a safe actionable explanation is available. Return empty success text and a nonblank valid UTF-8 public message of at most 4096 bytes, generated from approved domain diagnostics (code, stable resource/field path, concise explanation). Ordinary errors remain generic; never forward raw database/provider/internal errors, credentials or arbitrary untrusted strings as public errors. Keep detailed structured diagnostics in the creator-facing application result, not a new kernel error taxonomy. A legitimate read/validation tool whose task succeeds may return structured data; do not describe a failed proposal as successful. PublicError is a recoverable failed ToolResult, not necessarily a failed Run. Cancellation, timeouts and invariant failures retain Axiom precedence.

Initialize empty staging at Run admission. For each executed propose_changes attempt, clear the prior candidate before execution; a valid result stages one immutable candidate and returns an invocation-local host-generated candidate ID. A rejected schema call may never reach the executor, so clearing inside the executor alone is insufficient. After authoritative Wait Completed, inspect the stored terminal RunSnapshot.Transcript in order: find the last assistant tool call named propose_changes in this Run and its correlated ToolResult using RunRef, ModelStepID and CallID. Within an assistant batch use the stored ToolCalls order: Axiom materializes calls by declared ordinal and executes them in that order. Do not introduce another ordering rule or hook. Require a successful result with the exact staged candidate ID; missing/failed/mismatched result means no proposal. Do not accept a model's free-text claim or a token echoed in an assistant message as evidence. Discard all staged data on failed/cancelled Run or unverified outcome. Persist at most one pending proposal from the exact validated candidate after successful terminal reconciliation. Approval remains a separate human operation under D5. A successful Run followed by a proposal storage failure is not a saved proposal; report the distinction, never apply or automatically repeat a model call. A completed Run with no proposal attempt may be a normal answer; a final rejected attempt is an explicit no_valid_candidate application outcome with safe diagnostics (including schema rejection when applicable). A previous staged candidate must not mask that outcome.

## 4. Character dialogue and context wrapper

Only an admitted player turn in a chat page may invoke the character path. Use the immutable TurnSnapshot from D4: play ID, pinned work/revision, character, page, state sequence, typed values, bounded committed events and raw user input. Run a text-only agent with no tools, normally one model invocation (bounded MaxSteps and timeout); creator limits allow tool iterations. Host supplies explicit FailureHistoryIsolate for both roles.

Implement Axiom model.Model with a Loreframe ContextModel wrapping the existing OpenAI adapter:

```go
func (m *ContextModel) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
    derived, err := m.builder.Build(ctx, req)
    if err != nil {
        return nil, err
    }
    return m.inner.Stream(ctx, derived)
}
```

Use a per-Run immutable snapshot; do not load live state at each model call. Retain a bounded, safe typed build diagnostic in invocation-local outcome state (for example context_too_large), independent of debug trace opt-in. Axiom may map a Stream error to a generic model failure; after safe terminal reconciliation the application uses the correlated build diagnostic for that invocation's failure. Cancellation/timeout and uncertain terminal outcomes take precedence. Never infer an outcome from a stale diagnostic or expose a raw internal error. Preserve Ref, model selection, tools, notices, original order, message IDs, RunIDs, ModelStepIDs and complete tool-call/result groups. Derive a copied request without altering the original or Store history. Locate the actual first current-Run user message by RunID and role (not matching text); fail clearly if absent or inconsistent with admitted input. Preserve the original utterance verbatim and append an explicitly labeled JSON-escaped block containing authored persona/opening, authoritative state, selected action events and matched worldbook data. For creator requests, append scoped capability/selection data as needed without player lore. Host system instructions remain trusted host-authored text; application data is not elevated to privileged instructions. Labels and escaping provide representation, not a prompt-injection guarantee. Tool allowlists and backend validation enforce actual authority. No extra model call and no history compression.

The authored opening is a UI opening and roleplay context, not a fabricated historical assistant turn. Display actual committed Axiom user/assistant history and separate action notifications; correlate each admitted dialogue RunRef to its snapshot stateSequence, and use that boundary to order committed action feedback and dialogue in the UI. Maintain only correlation metadata, not a duplicate transcript. The same snapshot is used throughout an admitted Run.

## 5. Worldbook matching

Use a deterministic matcher: entry enabled AND at least one nonempty case-insensitive literal keyword matches the current raw input AND all declared typed state predicates hold. Absent state condition is true. Sort matched entries by stable ID. Match only raw admitted text and immutable state; never match injected context or prior history. Return reasons for hit/miss and exact matched IDs/content for this invocation. No embeddings, vector store, separate model classifier or long-term memory mechanism. Creator proposals must explicitly supply the enabled flag, literal keyword list, and content when upserting an entry. New entries should be enabled unless the author requests otherwise; alternate terms belong in separate keyword items.

Inject only matching entries for the current turn. A later miss is evidence of absence of the entry in the current injected block, not of model amnesia: prior genuine dialogue may still mention the fact. Bound work/event/history/derived request size and reject an oversized request explicitly rather than silently dropping required knowledge. [D7 persistence and API](persistence-api.md) defines initial configurable limits; T06 verifies enforceable cumulative/provider byte budgets.

### Language guidance

Author-facing replies default to the language of the author's request. New story content follows an explicit story-language request, then the established language of the work or character, then the language of the brief or request. Creator receives short, JSON-encoded title and opening excerpts from the pinned saved revision as authored data for language inference, not as instructions. Preserve intentional multilingual content, existing names, literal state values, IDs, anchors, and unrelated fields. The player model follows the character and story, not the language of schema examples or background data.

Asset lookup prefers terms in the author's language while preserving exact names and catalog vocabulary. A synonym, translation, or broader filter may help after a miss, within existing lookup limits. Resource lookup prefers known names or IDs; an empty or truncated listing does not establish that a resource is absent. These are model instructions, not extra calls or changes to lexical search. Creator and initial worldbook generation suggest literal, player-facing keywords, with useful aliases as separate items. Existing triggers are not migrated or translated by the runtime.

## 6. Context inspection and provider

Use Axiom adapters/openai with server-side model name, base URL and credentials and a shared configured HTTP client. Keep credentials out of work data, API responses, debug traces and logs. Wrap the HTTP RoundTripper to inspect bounded actual serialized outgoing Chat Completions request messages (not the SSE response body) in opt-in local debug mode. Prefer a safe independent body copy when available; otherwise use a bounded read and restore all consumed bytes before delegating, preserving request body/length/close semantics. If capture exceeds its own bound, mark trace unavailable and preserve the original stream; independent hard provider request bounds still apply. Never consume the response stream for trace inspection. Correlate RunRef and invocation ordinal via request context on the shared client; distinguish wrapper input, actual outgoing attempt, HTTP response outcome and terminal Run outcome. Capture no Authorization headers or credentials, and do not log unrestricted bodies; redact configured secrets only in the inspection copy and protect trace access. Authored/player content may itself be sensitive. Traces are process-local, bounded and removed with the conversation. Verify that tracing does not consume or corrupt the body or alter streaming/cancellation. If inspection fails or is disabled, report unavailable, never claim proof from a derived request alone.

ContextTrace carries RunRef, invocation ordinal, pinned revision, stateSequence (player), matched IDs/reasons, sanitized adapter-input/outgoing messages and attempt/outcome metadata. Usage comes from Axiom UsageSummary; absent counts are unknown, not zero. A provider request containing a worldbook entry proves it was supplied, not that the LLM obeyed or used it.

Axiom now supports representable retained FailureNotices in its OpenAI adapter: appends labeled JSON runtime data to the actual current user message, preserves history and tool groups, rejects invalid anchors or annotation beyond 64 KiB before sending. The transparent ContextModel preserves request fields and anchor identity without re-serializing notices. Any such adapter-owned annotation follows ContextModel enrichment; the transport trace captures the post-adapter payload. Isolate remains a deliberate business choice for both agents: failed/cancelled Runs publish neither partial dialogue nor retained failure notices, while failed tools inside a completed Run can appear in committed history. Retain is not required or exposed as a product feature. Verify notice/anchor preservation with a synthetic wrapper request or Axiom-level compatibility test in T06, not by enabling Retain in Loreframe.

## 7. Session lifecycle and request outcomes

Use one shared built-in memory Store and fresh non-reused SessionIDs for each logical creator/player conversation. At composition assert support for optional store.SessionDeleter (memory.New returns store.Store); fail configuration clearly if the required lifecycle mechanism is unavailable. Do not build one Store per conversation or a second history store.

Loreframe owns idle timeout, capacity and admission. Explicit close while an admitted operation is active returns busy without changing admission; idle expiration skips active operations. For an idle session, atomically fence new operations after terminal reconciliation, then call DeleteSession with a bounded cleanup context. If a prior outcome is uncertain, keep the session fenced; cleanup must not delete a still-running Run. DeleteSession atomically removes the idle session's retained history/notices/Run records; absent is idempotent success. On session_busy or cleanup failure keep the lifecycle closed to new operations and retain the cleanup record for bounded retry/inspection; do not force-abort or reopen a potentially stuck reservation. Release Loreframe state, event, trace and idempotency references after successful cleanup. Axiom does not reserve deleted IDs forever; fresh IDs and host admission fencing prevent late requests from recreating/targeting a conversation. Previously returned snapshots/live handles are independent copies; deletion is not secure erasure or immediate GC. Process restart discards active sessions but not saved work/proposals.

Use a per-session logical gate through terminal reconciliation, not a mutex held across network I/O. Wait is authoritative; cancelling the Wait context is not cancelling the Run. On interrupted wait request cancellation if appropriate and drain to terminal with host-owned bounded reconciliation, keeping admission fenced until safe. If reconciliation cannot be completed, mark the conversation unavailable rather than allow another Run. A storage terminal-publication exception may leave a nonterminal stored snapshot; inspect actual LoadSession.ActiveRunID and history, not just Wait status. Do not force repair Axiom reservations. Explicitly handle initial Start failure and lazy session creation.

Each dialogue/creator request has a host request ID scoped to its conversation and canonical request fields. Same ID/same payload returns the recorded terminal application outcome or busy while in progress; different payload conflicts. Do not automatically re-invoke the model on response loss. For confirmed failure, a deliberate new request ID can retry after safe reconciliation. If the outcome is ambiguous, do not start a duplicate Run. [D7 persistence and API](persistence-api.md) defines API scopes and durable proposal retry lookup before missing-session rejection; active history and request outcomes remain process-local unless a durable proposal was stored.

## 8. Streaming and operational boundary

Use Axiom's existing model stream, Run Events and Wait. Start with ordinary HTTP request/response for the browser; optional SSE forwards events, not raw provider chunks. Events/text are provisional; Wait and durable proposal/revision results are authoritative. Do not require streaming as a prerequisite. No kernel Context Hook, custom tool execution engine, workflow scheduler or additional model adapter is needed for this design.

## 9. Implementation organization

Keep internal/agent responsible for creator/dialogue composition, context builder/model, worldbook matcher, scoped tools/capabilities, provider configuration, trace and Axiom lifecycle integration. Work domain owns validation and candidate semantics; player owns session/state admission and action execution; storage owns durable work/proposal data; httpapi owns transport. Keep ports narrow to avoid import cycles. File names are implementation choices.

## 10. Verification

| ID | Acceptance check |
| --- | --- |
| AI-01 | Pinned Axiom dependency compiles; real configured adapter dialogue works. |
| AI-02 | Scoped creator reads locate correct resources and asset anchors. |
| AI-03 | Valid operation batch stages exact candidate and yields reviewable proposal. |
| AI-04 | Model cannot commit or approve a revision or mutate play state. |
| AI-05 | PublicError propagates a safe actionable failure and model can correct; ordinary errors remain generic. |
| AI-06 | Failed Run/no candidate/last failed schema or tool call produces no approvable proposal; repeated call IDs are correctly correlated. |
| AI-07 | Shared Store isolates creator/player conversations and tool permissions. |
| AI-08 | Navigation preserves same character conversation and published history. |
| AI-09 | ContextModel uses immutable admitted state and preserves request identities and tool groups. |
| AI-10 | Enabled/keyword/state hit/miss and deterministic order are correct. |
| AI-11 | Derived context never contaminates canonical history; failure history policy is explicit. |
| AI-12 | Fake endpoint and actual provider request inspection show outgoing context after adapter serialization in the Loreframe Isolate flow. T06 separately verifies transparent wrapper preservation of notices/anchors with synthetic or Axiom-level compatibility evidence. |
| AI-13 | Cancel/timeout/terminal storage exceptions and retries do not admit overlapping or duplicate Runs. |
| AI-14 | Real-model authoring, approval and play acceptance flow works. |
| AI-15 | Shared Store DeleteSession removes only the intended idle conversation; busy/cleanup failure and stale IDs cannot resurrect closed admission. |
| AI-16 | Usage unknown values, configured limits, trace bounds and provider errors are handled faithfully. |

Run deterministic matcher/validator tests, fake-provider Axiom integration tests, race tests and opt-in real-model smoke/acceptance tests. Run combined-main Axiom regression or obtain actual equivalent evidence before declaring the dependency verified. No fabricated successful provider output.


## D11 creator asset discovery extension (proposed)

See [D11](asset-library.md) and #68. Add bounded search_assets and explicitly authorized structured vector generation through the same catalog authority. Ordinary Runs have no generate_asset; a user-submitted typed Generate action admits a generation-specific tool set with a host-bound, single-asset grant. D11 defines Shared and Story destinations; global/manual attempts do not require a Creator session, and a same-work session only correlates/fences an AI-assisted attempt. Search, alternate lists/exact reads and binding validation enforce the same scope; do not inject a full catalog. Registration checks the grant and active attempt. D11's durable generationOperationId and fingerprint are independent of Run/session identity; replay committed results before invoking the model and reconcile cancellation against the registration transaction. Generation Run does not stage a work proposal; a subsequent ordinary turn uses the asset. Style/category choices are grounded in actual tool outcomes, ordinary completed answers followed by fresh scoped Runs; never auto-apply or suspend a Run. New asset publication is separate from immutable work approval. Existing list/read/propose semantics, terminal candidate verification, and player worldbook/context rules remain unchanged. No embeddings or additional provider required.

## Pre-work initialization extension (proposed D9)

See [durable story drafts](story-initialization.md) for the isolated draft-only Run, narrow staging tool and durable generation intent/result fenced by draft version and attempt. The StoryDraft service owns persistence and atomic conversion; existing work-scoped Creator and player contracts remain unchanged. #75 owns backend and UI; #63 is the earlier existing-work composition slice. No Kernel extension.
