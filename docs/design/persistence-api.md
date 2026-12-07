# Persistence and API design

Status: **D7 accepted design baseline (PR #1)**. Refines the durable and transport contracts for FR-01/02/03/04/05/06/07/08 and NFR-02/05/06/07/08/09/10/11. Builds on [requirements](../requirements.md), [domain model](../domain-model.md), [renderer](renderer.md), [player runtime](player-runtime.md), [work editor](work-editor.md) and [AI integration](ai-integration.md). Intended behavior, not an implementation claim.

## 1. Storage ownership

![Persistence and API architecture](../assets/diagrams/persistence-api.svg)

One Go service, SQLite, approved local assets, and bounded process-local memory. Persist works, immutable revisions and validated proposals. The work definition is a full JSON snapshot. Catalog assets must retain stable bytes across revisions and restarts. Browser edit buffers are unsaved local data. Play sessions, game state, events, request records for active sessions, Axiom canonical history and traces are process-local, with coordinated lifetime and cleanup. Restart invalidates old session IDs; durable works and pending proposals remain accessible. Model credentials are server-side configuration, never work data.

No separate Redis, queue, remote database, distributed lock, durable play recovery, persistent creator transcript or duplicate Axiom history.

## 2. Relational schema

Three core business tables. Column types: opaque identifiers/status/source/hash as TEXT, JSON as TEXT, UTC Unix millisecond timestamps as INTEGER. IDs are host-generated. Work title is read from the selected definition; no second editable title field. The repository may derive display metadata but never treat it as a separate authority.

| Table | Fields |
| --- | --- |
| works | id (PK), head_revision_id (required), created_at, updated_at |
| work_revisions | id (PK), work_id, parent_revision_id (nullable only for initial revision), definition_json, change_source (create/manual/ai/restore), request_id, request_hash, created_at |
| change_proposals | id (PK), work_id, base_revision_id, candidate_json, operations_json, diff_json, validation_json, status, applied_revision_id (nullable), source_session_id, source_run_id, request_id, request_hash, created_at, resolved_at (nullable) |

Required fields are NOT NULL except the explicitly optional ones (request metadata may be absent on an AI-applied revision because the proposal is the retry authority). Define UNIQUE(work_id,id) on revisions to support same-work composite foreign keys. Reference work ownership, (work_id,parent_revision_id), (work_id,base_revision_id), (work_id,applied_revision_id) and (works.id,head_revision_id) with foreign keys; declare the circular (works.id,head_revision_id) reference DEFERRABLE INITIALLY DEFERRED so the initial work and revision can be inserted in one transaction. Forbid cross-work references. CHECK allowed proposal/source states, applied_revision_id present iff applied, resolved_at present iff terminal, and initial parent absent iff create. No UPDATE or DELETE path for historical snapshots; protect work_revisions with SQLite BEFORE UPDATE and BEFORE DELETE triggers that abort the statement. T04 implements and verifies the actual migration SQL on real SQLite. No destructive work deletion API in this release.

Use partial unique indexes for global creation request_id on create revisions and (work_id,request_id) on manual/restore revisions; same scope must cover both manual and restore. Proposal UNIQUE(source_session_id,request_id) and UNIQUE(source_session_id,source_run_id) enforce one durable result per creator request/Run. CreatorSessionID is the same host-generated identifier as its Axiom SessionID, so the durable origin is also the creator API retry scope; no persisted ID mapping is needed. Store canonical request fingerprints (including operation kind and relevant scope/fields) with successful durable outcomes; compare them before replay. Enforce constraints within the transaction, not through an unchecked preliminary query. Index revisions by work/creation order and proposals by work/status/creation order. Lists use stable ordering and bounded pagination. Applied revision IDs are unique among applied proposals.

Keep WorkDefinition.schemaVersion inside the JSON snapshot; it describes the content format, not a database migration version or content revision number. Strict decode and validate at creation/commit; reject unsupported formats on read/play. Validate internal references in the domain, not separate SQL tables for every element. No JSON Patch reconstruction, event sourcing or full relational modeling of each page. Snapshots trade storage for straightforward version isolation and validation.

## 3. Repository and transactions

The work domain defines narrow repository operations: create/read/list work, read/list revisions, commit revision with expected head, save/read/list proposal, apply/reject proposal. SQLite implements them in internal/storage. Atomic use cases are repository operations, not independently callable insert/update pieces exposed to services. Domain computation and candidate validation occur before the short transaction where possible; transaction rechecks the exact validated candidate and all mutable preconditions. Never call a model inside a transaction.

- Create: allocate work and first revision IDs; insert work with initial head and revision in a single deferred-constraint transaction. No incomplete work is visible.
- Manual save: stage and validate from the exact base, insert revision, compare-and-set work head with UPDATE ... WHERE id = ? AND head_revision_id = ?, require one affected row, commit together. Restore uses an old snapshot as content and current expected head as parent; never move the pointer backwards.
- Save proposal: only after D6 terminal success and last-attempt correlation; persist the exact candidate, operations, diff, diagnostics and origin. Do not regenerate content during approval. If its base has become stale it may remain pending for review, but apply must reject it.
- Apply: check terminal replay first; for pending proposal revalidate immutable candidate; inside the transaction check status and base again, insert revision, CAS head, mark applied with revision ID and resolved timestamp. On stale head, commit only pending -> conflicted, with no new revision. All other write failures roll back, leaving pending and old head intact. Competing approval/rejection is serialized by transactional status checks.
- Reject: pending -> rejected, no revision change; repeated reject is idempotent. Other terminal status conflicts. Applied retry returns its existing revision even after head advances.

Use database/sql with a compatible SQLite driver chosen during foundation implementation (CGO/toolchain/distribution considerations). Enable foreign keys on every connection, WAL for file-backed databases, bounded busy timeout, and parameterized SQL. Keep a single serialized writer path/transaction admission (a simple single-connection configuration is acceptable if sufficient; avoid nested queries that deadlock it). Handle SQLite busy/transaction failure distinctly from semantic stale_revision; no silent rebasing or replay of ambiguous writes. Numbered transactional migration scripts, schema version metadata and startup verification; unknown newer schema fails clearly. Test real temporary SQLite files, reopen, contention, foreign keys and failure injection.

## 4. Request identity and retry

Request IDs are opaque bounded strings. Compare a deterministic fingerprint of validated normalized request data, not whitespace or JSON object key order. Include operation type, base revision, target IDs and other meaningful fields; reject ambiguous duplicate JSON keys. For durable writes check successful retry before mutable preconditions; transaction uniqueness handles racing duplicates. Identical request returns the original committed identity; differing payload in the same scope returns idempotency_conflict. Do not automatically create a new request ID on transport failure.

| Operation | Scope / durable authority |
| --- | --- |
| Create work | Global creation requestId; initial revision |
| Manual save / restore | Work ID + requestId; revision |
| Apply / reject proposal | Proposal ID + operation; terminal status and applied revision |
| Creator message | Creator session ID + requestId; process-local outcome, durable proposal when one exists |
| Player action / message | Play session ID + requestId, shared across operation kinds; process-local outcome |
| Start creator/play session | Fresh session ID; bounded process-local creation retry record keyed by requestId and kind |

For session creation, retain successful creation retry mappings while the session is retained; compare fingerprints including work/revision scope. On close, retained creation records report the closed outcome rather than resurrecting that session. Creation idempotency is only guaranteed while the bounded process-local creation record is retained; after its removal or process restart there is no deduplication promise, and any newly admitted creation uses a fresh non-reused session ID. Clients must not automatically retry uncertain creation after this boundary; deliberately start a new session with a new request ID. No crash-resumable session creation promise. For creator retries check the durable proposal lookup by original creator session ID/requestId before rejecting a missing active session; verify fingerprint and return a durable proposal result with origin and status, not invented lost reply/history. Non-proposal outcomes and failed creator outcomes are process-local only. If no durable proposal exists and the old session is gone, return session_not_found; never recreate the Run. Non-admitted busy/capacity responses may be retried with the same ID. Once admitted and recorded, terminal failures (action or model) replay that outcome, and an intentional retry uses a new requestId after safe reconciliation. Ambiguous admitted outcomes are never re-executed. Bound all records including failed attempts and terminal/no-proposal outcomes; never evict committed records while claiming retry safety. If capacity is exhausted reject new operations and allow close/new session. Do not promise exactly-once provider-side billing or recovery after process failure.

## 5. Approved asset catalog

The following records the original manifest-only baseline. The proposed [D11 asset knowledge library](asset-library.md) supersedes the no-BLOB/no-upload/no-generation restriction for bounded dynamic entries after #68 is approved and implemented; the existing manifest, immutable references, path safety for bundled assets and all revision/session contracts remain. Dynamic metadata and bounded bytes publish atomically in SQLite and share the catalog resolver. D11 adds a stable user generation identity and destination-bound (Shared or Story) fingerprint, persisted outcome, conditional registration/cancellation transaction and read-only recovery independent of transient session/Run identity. System assets remain bundled and read-only; Story ownership is authoring scope, not part of work-local references or immutable bytes. D11 supplies exact scope-aware search/read/registration/status DTOs, explicit promotion and the cross-scope conflict rules. A committed replay returns the existing asset before invoking the model; no resurrection of stale sessions or generic durable Run recovery. No raw SVG upload or arbitrary path/URL ingestion.

Use local approved image files and a manifest, not BLOB tables or arbitrary filesystem access. The manifest maps immutable catalogId to kind, relative server-owned path, content digest, dimensions/aspectRatio, description and optional normalized anchors. WorkDefinition.assets uses work-local keys with values {kind:"image", catalogId:"bookshop_v1"}; only the catalog resolver accesses paths. This chooses one canonical reference representation rather than accepting both authored paths and catalog IDs. The baseline renderer projects a work-local asset ID to a controlled URL /api/assets/{catalogId}. Once #68 implements D11, the application/transport projection emits the authorized owning-work scoped image URL for Story assets (including avatar, element and background in candidate, saved/historical and active-play views); System/Shared retain the controlled global route or the unified work-scoped route. D11 is authoritative for scope checks and byte serving; no new renderer reference model. Catalog ID and digest are stable across releases; never overwrite bytes or remove referenced assets. Check digest/geometry and availability during startup/validation; report missing/corrupt assets explicitly. Deliver the data directory and referenced assets together for portability.

Serve only catalog entries with verified safe root containment and approved content type, no directory listing, arbitrary paths, remote URLs or script injection. SVG is maintainer-approved trusted bundled/catalog content rendered as an image; verify immutable bytes and safe paths, set appropriate serving headers, and allow no inline executable markup or active SVG execution. No arbitrary user/model SVG upload or general-purpose sanitizer subsystem. Use immutable cache semantics only for immutable URLs. New art can be supplied by the maintainer in the local catalog without changing platform logic. No user upload platform or image generation service. D3 coordinate and accessibility constraints apply.

## 6. HTTP resource boundaries

Use ordinary same-origin HTTP + JSON, except asset bytes. Default browser flow is synchronous final response; SSE remains optional. Handlers strictly decode bounded typed bodies, validate scope and delegate to application services. Handlers do not execute SQL or run Axiom directly. Do not create generic transport/domain abstractions without need.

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
| GET | /api/works/{id}/proposals | Durable proposal summaries; optional `order=newest` for Studio history |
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

Studio's `order=newest` reverses proposal creation order, with an order-specific cursor that must be reused in the same mode. The default order is unchanged. The compact headline and change count in proposal summaries are derived from the validated diff, not assistant prose.

The creator message route supersedes the earlier POST /api/works/{id}/proposals outline; not every message creates a proposal. Work/proposal resources are durable; creator and play conversations are not. No publish or arbitrary action-ID execution endpoint.

## 7. Critical request/response contracts

These are logical JSON contracts. T09 freezes the common error envelope and work/preview DTOs and contract tests; T10 freezes creator/player session DTOs and tests using T07/T08 application contracts. Publish reviewed wire fixtures before dependent frontend work.

- Create work: {requestId,title,character:{name,persona,optional avatarCatalogId},opening}; returns {workId,revisionId}. Work service generates IDs and the initial chat page.
- Manual revision: {requestId,baseRevisionId,operations:[...]}; returns {workId,revisionId,parentRevisionId}. Restore: {requestId,baseRevisionId,sourceRevisionId}; same response.
- Preview: {pageId,source:{kind:"revision",revisionId}} or source kind manual with baseRevisionId and operations, or source kind proposal with proposalId. Validate scope and candidate and return source identity plus PageView with default state and disabled chat input. Inspect the exact durable proposal candidate in any status, with proposalId, baseRevisionId and proposalStatus in the source identity; report validation/asset failures explicitly. Preview is read-only and does not grant apply permission. No fake revision ID for unsaved content; use explicit candidate source and omit committed revisionId in that case. No writes or live play session.
- Create creator session: {requestId}; returns creatorSessionId bound to path work ID and equal to its host-generated Axiom SessionID. Create play: {requestId,workId,revisionId}; returns playSessionId and committed initial view/feed. Host generates Axiom IDs.
- Creator message: {requestId,baseRevisionId,input,optional selection:{kind,id,parentPageId}}. Require current saved base at admission (not browser draft); pin it for Run; recheck head at apply. On success return {runRef,runStatus,outcome,optional reply,optional proposalId,optional proposalStatus}. runStatus is the actual Axiom status, not the application outcome; for successful terminal or durable proposal replay it is completed. outcome is answer for a completed Run with no proposal attempt, or proposal_saved for a completed Run with a durably saved proposal. A same-ID durable replay returns proposal_saved with its original RunRef and current proposalStatus; omit reply if unavailable, never invent history. On failure use the common error envelope (with known runRef/runStatus in error.context): no_valid_candidate (422) for a completed Run whose final proposal attempt failed; storage_failed (500) for known proposal persistence failure; outcome_unavailable (500) for an admitted operation that cannot be safely reconciled; model_failed/model_timeout for corresponding reconciled failures. Only report a known outcome; do not fabricate a terminal Run status when uncertain. A build failure uses its safe typed application diagnostic when applicable. No approval by text.

The optional [Creator activity stream](creator-activity.md) observes redacted events for a matching request ID. It never submits, cancels, or retries a Creator message.
- Apply/reject: exact proposal path identity, no editable candidate in the body. Return authoritative proposal status and appliedRevisionId if applicable. First apply against a stale head commits pending -> conflicted without inserting a revision and returns HTTP 409 stale_revision with error.context={proposalId,proposalStatus:"conflicted",currentHeadRevisionId}. Later apply to a conflicted/rejected proposal returns 409 proposal_terminal, including its identity/status and current head when known; no further writes. Replaying applied approval returns its original appliedRevisionId regardless of later head changes.
- Player activation: {requestId,pageId,elementId,expectedStateSequence}. Resolve binding from pinned definition; no client action/effect input. Return {stateSequence,actionEvent,pageView} from committed snapshot. Replay preserves original event and sequence.
- Player message: {requestId,expectedStateSequence,input}. Check current chat page/state after retry lookup and admission; use immutable snapshot. Return RunRef, committed reply/history reference, stateSequence and available trace reference. On uncertain outcome reconcile rather than reissue. StateSequence does not order dialogue turns; use committed history order and RunRef/request correlation to avoid duplicate messages and stale responses.

PageView includes schemaVersion, revision/source identity, stateSequence, page layout/elements and display-safe character/asset references as appropriate. Omit hidden elements and internal action effects, condition expressions, persona prompts and worldbook content from ordinary player responses. Feed uses authored opening, actual committed history and separate action feedback, correlated by D6 turn boundary metadata. Do not duplicate canonical history. Creator/debug routes intentionally expose authorized work/trace data in local single-user mode. List responses support bounded limit/cursor or equivalent deterministic pagination, including trace inspection.

## 8. Errors and cancellation

Return successful resource-specific DTOs; use a common error envelope:
```json
{"error":{"code":"invalid_reference","message":"Referenced action does not exist.","details":[{"path":"pages.shop.elements.delivery.actionId","code":"invalid_reference"}]}}
```

| HTTP status | Typical code |
| --- | --- |
| 400 | malformed_request / invalid_input |
| 404 | work_not_found / revision_not_found / session_not_found / session_expired / proposal_not_found |
| 409 | stale_revision / stale_state / busy / idempotency_conflict / proposal_terminal / session_closed |
| 413 | request_too_large |
| 422 | invalid_work / invalid_reference / invalid_element / action_not_allowed / context_too_large / candidate_too_large / diff_too_large / no_valid_candidate |
| 429 | capacity_exceeded |
| 500 | storage_failed / execution_failed / outcome_unavailable / cleanup_failed |
| 502 | model_failed |
| 504 | model_timeout |

Work validation errors carry a phase, and the phase, not a detail code alone, selects the envelope. Request phase: the raw body or operation batch exceeds its byte limit (413 request_too_large) or is not well-formed JSON of the expected shape, including duplicate keys and trailing data (400 malformed_request). Operation phase: well-formed operation input is invalid, such as an unknown operation, missing or disallowed fields, invalid target IDs or too many operations (400 invalid_input). Candidate phase: an accepted document or batch cannot produce a valid candidate from its base, including missing operation targets, invalid final content, candidate_too_large and diff_too_large (422). Detail codes in error.details refine the cause and may be finer than the top-level code; for example a duplicate_key detail appears under 400 malformed_request, and an invalid_input detail on an invalid candidate appears under 422. A review diff over its limit is rejected with diff_too_large, never truncated. T09 owns the HTTP mapping.

The optional error.context contains typed operation-specific fields such as proposalId, proposalStatus, currentHeadRevisionId, runRef and runStatus where known; never include fabricated status or raw internal errors. Use explicit typed error codes and safe diagnostics, not raw error strings or HTTP status alone. Tool failure can be corrected inside a completed Run. Never report a committed proposal merely because Run completed. After durable creator proposal replay lookup, use 404 session_not_found for absent/removed sessions (404 session_expired only if known). Active competing requests/close return 409 busy without changing admission; idle expiration skips active operations. Once idle cleanup fences admission, new operations and retained creation replays return 409 session_closed. DELETE retries cleanup only; successful close returns 204, cleanup failure returns 500 cleanup_failed and keeps admission fenced. A missing session on DELETE returns 404 session_not_found; no recreation. A known admitted operation whose outcome cannot be safely reconciled returns 500 outcome_unavailable; its conversation stays fenced against new operations until safe reconciliation, including close if the underlying Run may still be active. Do not use outcome_unavailable for a missing old session or as permission to retry a Run. On client disconnect or deadline, request cancellation as appropriate and keep the D4/D6 gate until actual terminal reconciliation; a cancelled Wait alone does not cancel the Run. Model deadline and HTTP timeouts must permit the configured Run/cleanup lifecycle or return an explicit uncertain result. Never roll back an already committed gameplay action because a later model call fails.

## 9. Resource bounds and configuration

Initial configurable defaults for local use, not performance claims:

| Limit | Initial value |
| --- | --- |
| JSON request body | 1 MiB |
| WorkDefinition / candidate | 256 KiB each |
| Operations per batch | 64 |
| Total active/closing retained sessions | 32 |
| Concurrent model Runs | 4 |
| Successful actions per play session | 128 |
| Model turn attempts per logical conversation | 32 |
| Idle timeout | 30 minutes |
| Character / creator MaxSteps | 1 / 16 |
| Run timeout / invocation timeout | 120 s / 60 s |
| Per detailed trace | 256 KiB |

Also enforce explicit bounded field/resource counts, message/input size, tool arguments/results, accumulated retained history/Run records, event/result and trace bytes, total provider request/response bytes and list page sizes. Implementation must set/test exact compatible byte budgets and count attempted Runs and failed request records, not only successes. Enforce streaming byte limits while reading/producing data rather than only after an unbounded allocation; verify actual adapter/transport behavior and provider output controls. Axiom steps/time/usage do not alone guarantee a token or memory budget. Report an explicit limit error, do not silently trim required worldbook/history or evict live idempotency records. Reject overlarge authored snapshots, including candidate/diff/validation storage and API response amplification. No claimed hard memory or throughput guarantee until measured.

Use server configuration for listen address, DB path, asset catalog path, LLM base URL, model, key, provider usage option and debug trace opt-in. Example names: LOREFRAME_ADDR=127.0.0.1:8080, LOREFRAME_DB_PATH=./data/loreframe.db, LLM_BASE_URL, LLM_MODEL, LLM_API_KEY, LOREFRAME_DEBUG_TRACE=false. Provide env/config example without secrets. Model settings cannot be overridden by story data or ordinary API callers. Use explicit HTTP connection/read/write/cancellation policy compatible with bounded Run execution.

## 10. Deployment and security

Serve built web UI and API from one local Go service (embed or static files). See [standalone release](standalone-deployment.md) for embedded builds. Default to loopback and same origin; enforce allowed Host/Origin on browser writes to mitigate cross-site/localhost attacks; no permissive CORS. Use bounded request parsing, safe text rendering, approved image content, server-side credentials and redacted diagnostics. Trace routes disabled by default; only explicit local debug mode exposes sanitized outgoing messages. Protect data directory with local permissions. Do not commit secrets, private assessment materials or generated builds. Provide startup, configuration, restart and verification instructions.

Local single-user scope is intentional. Separate product roles are not authenticated principals. Do not expose this version as a public multi-tenant service; public deployment needs authentication, authorization, isolation, privacy and further security work. No Docker/Kubernetes requirement.

## 11. Verification

| ID | Acceptance check |
| --- | --- |
| S-01 | Create work and initial revision atomically. |
| S-02 | Saved work, history of revisions and pending proposals survive restart. |
| S-03 | Historical snapshots remain immutable and independently readable. |
| S-04 | Reject cross-work foreign keys and invalid parent/head/proposal state. |
| S-05 | Concurrent expected-head commits have only one winner; distinguish lock contention. |
| S-06 | Apply revision/head/proposal atomically, including concurrent reject and stale conflict. |
| S-07 | Duplicate create/save/restore/apply/reject returns original outcome; mismatched ID conflicts. |
| S-08 | Fault injection and rollback leave previous work playable. |
| S-09 | Approved asset bytes/references remain stable for old revisions; reject traversal/corruption. |
| S-10 | Strict DTOs, same-origin protections and redacted/player-safe responses. |
| S-11 | Configured body, resource, history, trace and concurrency limits are enforced. |
| S-12 | Restart does not recreate stale player/creator conversations. |
| S-13 | Incompatible DB/work schema versions fail clearly. |
| S-14 | Creator retry after response loss/restart finds stored proposal without another Run. |

Test actual SQLite and HTTP handlers, not mock-only persistence. Cross-check D3/D4/D5/D6 scenarios, deterministic fixtures, race/fault tests and real-provider acceptance. Exact driver, schema migration SQL, DTO implementation and budget tuning belong to scoped implementation issues; the agreed semantics above are mandatory.

## Pre-work initialization extension (proposed D9)

[Durable story drafts](story-initialization.md) extends D7 with an independent pre-work aggregate, bounded operation records, draft/version-scoped generation and read-only durable status, and atomic conversion into a valid Work and initial Revision. #75 implements the reviewed draft API, migration and new/resume UI after #68, using the #83 creation entry. Existing POST /api/works wire contract and independent durable replay remain authoritative; share initial-work validation and transaction primitives. No Work/Revision/Proposal writes before confirmation, no automatic model invocation on recovery, and no T17 conversation persistence.
