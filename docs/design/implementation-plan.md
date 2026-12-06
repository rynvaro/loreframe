# Implementation plan

Status: **D8 accepted by the maintainer and merged in PR #1**. Scoped review follow-ups #2–#7 were resolved in PR #8. D3 appearance refinement R-12 was accepted in PR #34. T01–T13 are merged. D9 and D10 refinements were merged in PR #46; T16 and T15.1–T15.3 are merged; #62 is closed; the #82 product map and migration amendment is proposed; T16 and T15 are tracking gates with individually reviewed child tasks. This document defines the plan, not evidence of completed features. See [requirements](../requirements.md), [architecture](../architecture.md), [domain model](../domain-model.md), [renderer](renderer.md), [player runtime](player-runtime.md), [work editor](work-editor.md), [AI integration](ai-integration.md), [persistence and API](persistence-api.md) and [roadmap](../roadmap.md).

## 1. Implementation principles

Build the limited accepted feature set with reliable, testable engineering. Do not expand product scope or introduce speculative infrastructure. Use dependency order and integration risk, not a preference for early visual feedback. Integration slices verify the design rather than replace it. Do not hardcode any story in platform code. The Quiet Bookshop is a development fixture; the reference acceptance work must be authored using the real editor and AI workflow. Do not commit private assessment materials.

D1–D7 establish the business contracts. D8 organizes implementation and closes identified contract ambiguities. D9/D10 refine product presentation and frontend ownership without changing those business contracts; review these refinements before their dependent tasks. The design baseline has been accepted and merged; resolve relevant scoped review follow-ups before their dependent tasks. Ordinary code changes use focused issues and reviewed PRs; a new design review is needed only for a material change to an accepted contract.

## 2. Recommended engineering directory

```text
loreframe/
├── cmd/
│   └── loreframe/
│       └── main.go
├── internal/
│   ├── work/
│   ├── player/
│   ├── agent/
│   ├── storage/
│   │   └── migrations/
│   ├── assets/
│   └── httpapi/
├── web/
│   ├── src/
│   │   ├── renderer/
│   │   │   ├── layouts/
│   │   │   └── components/
│   │   ├── editor/
│   │   ├── player/
│   │   └── api/
│   └── package.json
├── assets/
│   ├── catalog.json
│   ├── backgrounds/
│   ├── characters/
│   └── objects/
├── testdata/
│   └── works/
│       └── quiet-bookshop/
├── tests/
│   ├── integration/
│   └── e2e/
├── docs/
│   ├── design/
│   │   ├── renderer.md
│   │   ├── player-runtime.md
│   │   ├── work-editor.md
│   │   ├── ai-integration.md
│   │   ├── persistence-api.md
│   │   └── implementation-plan.md
│   ├── assets/
│   ├── requirements.md
│   ├── architecture.md
│   ├── domain-model.md
│   └── roadmap.md
├── .env.example
├── .gitignore
├── AGENTS.md
├── Makefile
├── go.mod
├── go.sum
└── README.md
```

This is the recommended target structure, not a mandate to create empty directories, packages, interfaces or placeholder files. Create directories when their first concrete responsibility is implemented. The package boundaries and ownership below are architectural constraints; exact filenames and local decomposition remain implementation decisions. Keep build artifacts and runtime data out of Git. Use English for repository material under AGENTS.md.

| Location | Responsibility and dependency boundary |
| --- | --- |
| cmd/loreframe | Composition root, config, startup/shutdown, HTTP server and concrete dependency wiring. |
| internal/work | Authored model, shared condition evaluator, validation, typed operations, diff, revision/proposal use cases and required storage/catalog ports. No SQLite, HTTP or Axiom implementation dependency. |
| internal/player | Play session state, admission, action execution, events, PageView projection and dialogue boundary. Uses work contracts; does not import concrete AI/provider or SQLite implementations. |
| internal/agent | Axiom composition, scoped creator tools, character dialogue adapter, context/model wrapper, worldbook matching, tracing, session lifecycle mechanism integration. Implements narrow player/work-facing contracts; no HTTP handlers or database SQL. |
| internal/storage | SQLite adapter, numbered migrations, atomic repository use cases, durable retry lookup. Implements work ports; no model calls. |
| internal/assets | Approved catalog manifest, content identity, safe local resolution and metadata. Implements required domain-facing catalog contract without a work-to-infrastructure dependency. |
| internal/httpapi | Typed HTTP requests/responses, validation of transport scope, error mapping and delegation to application use cases. No SQL or direct Kernel execution. |
| web/src/renderer | Shared layouts/components, typed display props and callbacks. No business-state mutation or HTTP access. |
| web/src/editor | Resource forms, edit buffer, preview, AI assistant/review, revision history. |
| web/src/player | Session controller, feed, navigation, action/message requests, feedback and debug inspection. |
| web/src/api | Typed client, DTOs and transport error handling. |
| assets/ | Approved immutable story image files and catalog manifest; no Go package. |
| testdata/works/quiet-bookshop/ | Independent authored fixture for domain, renderer, runtime and integration tests. |
| tests/integration, tests/e2e | Cross-package and browser workflows; ordinary Go unit tests stay beside the implementation. |
| docs/assets/ | Documentation diagrams and logo, separate from runtime story assets. |

Avoid cyclic imports. The composition root wires concrete implementations into narrow consumer-owned interfaces where needed. Do not introduce a generic shared/contracts package simply to move types; keep authority with the owning domain. For preview, reuse the same projection without a real play session. Use the Go domain model and agreed wire fixtures as the canonical contract; establish shared JSON examples, strict decoding tests and matching TypeScript DTOs. Schema generation is optional, not a prerequisite.

## 3. Dependency-based work breakdown

![Original D8 implementation dependencies](../assets/diagrams/implementation-dependencies.svg)

The diagram above records the original D8 dependency baseline. The additive D9/D10 sequence is T12/T13 → T16.1 → T16.2 → T16.3 → T16.4 → T16 acceptance → T15.1 → T15.2 → T15.3 → T15.4 → T15.8 → T15.9 → T15.4a → T15.5 → T15.4b → T15.6 → T15.7 → T15 usability acceptance → T14; the updated table below is authoritative.

T01–T16 are stable top-level planning IDs; T17 is an optional design gate. T16 and T15 are tracking/acceptance gates with numbered child issues; do not count the gates as additional coding PRs. T16 precedes T15, which precedes T14. The linked GitHub Issues in the table are the implementation backlog; each issue records its actual prerequisites and applicable acceptance checks. A dependency may be satisfied by a reviewed stable contract where expressly noted; otherwise it means the implementation is merged and verified. Milestone groupings in the roadmap are verification gates, not mandatory serial phases.

| ID | Issue title | Prerequisites | Main requirement/check references |
| --- | --- | --- | --- |
| [T01 / #9](https://github.com/rynvaro/loreframe/issues/9) | Project initialization | None | NFR-09/10/11 |
| [T02 / #11](https://github.com/rynvaro/loreframe/issues/11) | Work domain model and asset catalog | T01 | FR-02, R-03/09/11, S-09/13 |
| [T03 / #12](https://github.com/rynvaro/loreframe/issues/12) | Domain change engine | T02 | E-04/05/06/11 |
| [T04 / #13](https://github.com/rynvaro/loreframe/issues/13) | SQLite repository and work services | T03 | E-01/02/07–10/13/14, S-01–08/13 |
| [T05 / #14](https://github.com/rynvaro/loreframe/issues/14) | Player runtime and PageView | T02 | P-01–12/14/17, R-06/07 |
| [T06 / #15](https://github.com/rynvaro/loreframe/issues/15) | Axiom integration foundation | T01 | AI-01/05/12/13/15/16 |
| [T07 / #16](https://github.com/rynvaro/loreframe/issues/16) | Character dialogue and worldbook | T05, T06 | FR-06/07, AI-07–13/15/16, P-13–16 |
| [T08 / #17](https://github.com/rynvaro/loreframe/issues/17) | Creator agent and proposal generation | T03, T04, T06 | FR-03, AI-02–07/13, E-15, S-14 (durable origin/retry) |
| [T09 / #18](https://github.com/rynvaro/loreframe/issues/18) | Work and preview API | T04, T05 | E-01–06/09–14, S-10/11 |
| [T10 / #19](https://github.com/rynvaro/loreframe/issues/19) | Creator and player session API | T07, T08, T09 | P-08–17, S-10–12/14 |
| [T11 / #20](https://github.com/rynvaro/loreframe/issues/20) | Shared frontend renderer | T02, reviewed T05 PageView contract | R-01–12 |
| [T12 / #21](https://github.com/rynvaro/loreframe/issues/21) | Work editor frontend | T09, T10, T11 | E-01–15, R-12 |
| [T13 / #22](https://github.com/rynvaro/loreframe/issues/22) | Player frontend | T10, T11 | FR-04–07, R-04–08, P-14–16, R-12 |
| [T14 / #23](https://github.com/rynvaro/loreframe/issues/23) | End-to-end acceptance and delivery | T12, T13, T15 | AC-01–07, AI-14, R-12, full regression |
| [T15 / #45](https://github.com/rynvaro/loreframe/issues/45) | Product UI/UX refinement and localization (integration gate) | T16; all eleven ordered T15 child gates accepted | D9, visual/usability approval, full regression |
| [T16 / #47](https://github.com/rynvaro/loreframe/issues/47) | Frontend refactoring integration gate | T12, T13; T16.1–T16.4 merged | D10, behavior preservation, full regression |
| [T16.1 / #48](https://github.com/rynvaro/loreframe/issues/48) | Shared API and transport | T12, T13; reviewed D10 | Exact wire contracts |
| [T16.2 / #49](https://github.com/rynvaro/loreframe/issues/49) | Editor domain and head coordinator | T16.1 | E-01–15, recovery and admission |
| [T16.3 / #50](https://github.com/rynvaro/loreframe/issues/50) | Creator, proposal/history and play-entry lifecycle | T16.2 | E-15, P-08–17, cleanup |
| [T16.4 / #51](https://github.com/rynvaro/loreframe/issues/51) | Forms and presentation composition | T16.3 | Full behavioral regression |
| [T15.1 / #52](https://github.com/rynvaro/loreframe/issues/52) | Shell, routes, player gallery and localization foundation | T16 gate | D9, navigation and locale lifecycle |
| [T15.2 / #53](https://github.com/rynvaro/loreframe/issues/53) | Creator Studio presentation | T15.1 | D9, E-01–15 |
| [T15.3 / #54](https://github.com/rynvaro/loreframe/issues/54) | Player presentation and visual acceptance | T15.2 | D9, R-12, P-14–16, full regression |
| [T15.4 / #62](https://github.com/rynvaro/loreframe/issues/62) | Real-provider creator diagnosis and early rendered scene proof (closed) | T15.3, reviewed D9 follow-up | Actual retrieval/tools, approved art, candidate and saved play, same-action hotspot, bounded diagnostics |
| [T15.8 / #82](https://github.com/rynvaro/loreframe/issues/82) | Product information architecture, design system, migration and asset authorization design gate | T15.4 complete | Reviewed [product map/SVGs](product-map.md), scoped D11 DTOs, docs synchronized; no code |
| [T15.9 / #83](https://github.com/rynvaro/loreframe/issues/83) | Shared visual system and application shell | T15.8 accepted and merged | [Visual foundation](visual-system.md), exact routes, gallery/entry/library parity and actual responsive evidence |
| [T15.4a / #68](https://github.com/rynvaro/loreframe/issues/68) | Extensible asset knowledge library, standalone UI and reusable contextual components | T15.9, reviewed D11 | Durable scoped upload/generation/promotion, bounded retrieval, actual Assets UI, tested picker/AI choice contracts and components |
| [T15.5 / #63](https://github.com/rynvaro/loreframe/issues/63) | AI-first existing-work and contextual workspace | T15.4a | Same controller/guards, contextual editing, proposal preview, Versions/Advanced and actual picker/verified AI choice integration |
| [T15.4b / #75](https://github.com/rynvaro/loreframe/issues/75) | Durable story drafts and initialization backend + UI | T15.4a | [Draft lifecycle and atomic conversion](story-initialization.md), actual new/resume and recovery |
| [T15.6 / #64](https://github.com/rynvaro/loreframe/issues/64) | Guided operations and preview | T15.4b | Valid references, ratio, atomic draft batch, selected preview/field errors; reuse #68 picker |
| [T15.7 / #65](https://github.com/rynvaro/loreframe/issues/65) | Usability rehearsal and integrated acceptance | T15.6 and obsolete presentation retired | AI/manual creation and actual task flow, full verification, visual quality and maintainer approval |
| [T17 / #66](https://github.com/rynvaro/loreframe/issues/66) | Optional session continuity design | T15.7 feedback; not a T14 dependency | Separate persistence decision; no implementation yet |

All 74 module-level checks (R-01–12, P-01–17, E-01–15, AI-01–16, S-01–14) remain authoritative in their source documents. Mapping above assigns primary implementation/verification responsibilities; a check can require several layers and is not declared passed by implementing only one layer.

### T01 — Project initialization

Initialize Go module, compatible toolchain, React/TypeScript project, configuration loading, Makefile build/test/lint/run targets and reproducible local verification commands. Select SQLite driver based on Go compatibility, CGO and distribution; pin the reviewed Axiom source baseline and verify resolution. The actual combined regression/provider smoke gate belongs to T06. Provide safe config examples and ignore rules. Acceptance: reproducible backend/frontend build and basic local tests without live model secrets. Do not create .github/workflows or configure GitHub Actions. No speculative package scaffolding.

### T02 — Work domain model and asset catalog

Implement D2/D3/D7 authored types, strict decoding, typed conditions, action/effect/variable/worldbook definitions, layout/component capability descriptors, complete reference validation, approved catalog/digests/geometry and Quiet Bookshop fixtures. Freeze the canonical work JSON contract, typed fixture examples and validation rules before downstream work. Ensure map keys are resource IDs, elements are ordered with stable IDs, and assets use catalogId. Acceptance: valid fixtures pass; invalid types, duplicate keys, dangling references, invalid geometry, unsupported layouts/schema and unsafe/missing assets fail clearly. No model, SQL or story-specific runtime logic.

### T03 — Domain change engine

Implement typed operation batches, candidate copy, ordered application, final validation, deterministic resource/field/order diff and structured domain errors. Keep upsert_page non-destructive to elements and upsert_element replacement position stable. Acceptance: same manual/AI operations yield the same candidate; valid cross-reference creation succeeds; failed batch leaves immutable base unchanged; local component replacement preserves action ID. No database or model dependency.

### T04 — SQLite repository and work services

Implement D7 migrations, three business tables, work creation, version read/list/save/restore, proposal storage/apply/reject and durable request fingerprints/uniqueness. Implement atomic use-case repository ports; revalidate candidate before commit. Test real temporary SQLite databases, deferred/same-work FKs, CAS conflict, concurrent approval/rejection, rollback fault injection, immutable historical snapshots and restart. Acceptance: durable writes and replays satisfy D5/D7; prior playable revisions and pending proposals survive restart. No model call in a transaction.

### T05 — Player runtime and PageView

Implement D4 session lifecycle, pinned revisions, independent state, action executor, admission, state sequence, action idempotency, events, capacity and D3 PageView projection. Define reviewed PageView wire fixtures early for T11. Use a narrow revision reader/fake fixture and fake dialogue boundary for deterministic tests; T04 integration occurs later. Acceptance: atomic effects and event/result commit, stale/hidden/disabled rejection, replay, session isolation, navigation and cleanup tests including race detector. Actual Axiom terminal reconciliation is completed by T07/T10, not simulated as verified.

### T06 — Axiom integration foundation

Independently verify the pinned Axiom source baseline, combined-main regression evidence, real compilation, fake OpenAI-compatible endpoint, text/multi-turn/tool smoke tests and opt-in real-provider compatibility. Establish shared memory Store and SessionDeleter capability, provider config, run composition, PublicError, Wait/Cancel reconciliation, ContextModel wrapping and bounded HTTP trace transport. Check representative supported tool schemas now; actual Loreframe operation schema compatibility belongs to T08 after T02/T03. Verify enforceable input/output/history/trace limits and safe provider error handling. Acceptance: documented tests demonstrate required Axiom contracts and configured provider; no new kernel abstraction unless concrete failure warrants review. Keep the deterministic local verification suite independent of paid providers.

### T07 — Character dialogue and worldbook

Integrate D4 TurnSnapshot and gate with D6 character agent, deterministic raw-input keyword/state matcher, immutable request enrichment, committed history, event ordering, safe retries and actual outgoing context trace. No character tools or implicit state mutation. Acceptance: fake endpoint proves matched/missed entries, state and history in actual wire messages, unchanged canonical history and proper cancel/failure cleanup; configured real model confirms state-aware dialogue. Preserve old action commits on model failure.

### T08 — Creator agent and proposal generation

Implement scoped list_resources, read_resource and propose_changes with domain capability data, approved asset metadata, supported tool schemas and PublicError. Bind exact saved base per Run, stage a complete candidate, correlate the last tool attempt with successful result and host candidate ID, persist only after terminal success. Test schema rejection before executor entry, repeated tool call IDs, invalid-then-corrected proposals, failed Run, no proposal, provider failure and durable save error. Acceptance: creator cannot directly approve/commit; valid final candidate is reviewable and survives restart. Verify actual schema with fake and real provider.

### T09 — Work and preview API

Implement D7 work/version/restore/preview/proposal review/apply/reject, capabilities, asset routes and health. Freeze common error envelope and work/preview DTOs with contract tests, bounded decoding, same-origin/Host protection and safe serving. Preview exact saved/manual/proposal candidate through shared PageView without mutation or live session. Acceptance: HTTP tests cover all work operations, structured errors, safe assets, conflicts, replays and no hidden data leakage.

### T10 — Creator and player session API

Implement creator and play session creation/read/close, creator messages, element activation, dialogue and opt-in traces. Connect actual T04/T05/T07/T08 services, freeze session-specific DTOs and tests using T07/T08 application contracts, enforce admission and coherent outcomes. Verify retry before mutable preconditions, durable creator proposal lookup even after restart, closed-session fencing, cancellation and timeout/terminal reconciliation. Acceptance: actual API integration tests prove isolation, committed feed ordering, state-aware model inputs, capacity/error semantics and no duplicate application effects or model calls on retained request replays.

### T11 — Shared frontend renderer

Implement static layout/component registries, chat/scene layouts, button/hotspot/image/text renderers, normalized coordinates, responsive geometry, accessible hit targets, visibility/enabled presentation and activation callbacks. Use reviewed PageView fixtures without depending on live HTTP. Verify TypeScript compatibility and registry/capability agreement, responsive/touch/keyboard behavior, invalid view handling and missing assets. Acceptance: same renderer presents different work fixtures and supports both editor and player; no story-specific branches or duplicate game rules. Establish the shared visual tokens and browser-local System/Light/Dark appearance controller per D3 §8.1. Verify both themes with the existing fixtures (R-12), including system default and preference persistence, without changing artwork or geometry.

### T12 — Work editor frontend

Implement creation/reopen, resource navigation, typed property forms, edit buffer, preview, saved-version selection, assistant conversation, proposal diff/approval/rejection, historical restoration and play entry. Reuse T11. Manual edit UI may start on reviewed T09 contracts while T10 completes; full acceptance requires both. Test dirty state, invalid references, conflicts, stale proposals, retry and reopen/restart. No separate visual design engine, automatic merge or publication system. Use the shared T11 appearance tokens/controller for the entire workbench and add the accessible theme control to the editor toolbar. Verify readable forms, review/diff states and preservation of unsaved edits when switching appearance (R-12).

### T13 — Player frontend

Implement play selected revision, session controller, shared renderer, feed, actions/navigation, character input, event feedback and local debug inspection. Reconcile stale/busy/replayed responses without duplicating events or messages. Test phone widths, same-session navigation, state visibility and actual context display. Acceptance: no story-specific UI code; real model failure is visible and prior gameplay remains intact. Reuse the same theme tokens, preference and accessible appearance control in the player header or menu. Verify chat, scene, feedback and debug UI in both themes at phone/desktop widths; theme changes preserve live session and feed (R-12).

### T14 — End-to-end acceptance and delivery

Use the platform to create the required reference work and perform all AC-01–07 flows. Supply approved story artwork and anchors as data, not source changes; retain initial, scene, local interaction and final worldbook revisions. Exercise both worldbook match and miss with actual outgoing model messages, failure recovery and historical playback/reopen. Run full regression, startup/restart verification and mobile browser checks. Provide runnable source, config/verification instructions, concise one-to-two-page architecture summary plus diagram, two design tradeoffs, new-scene extension example and truthful recording or screenshot evidence. Do not commit private assessment materials or model credentials. No mocked output presented as real provider success. Verify integrated editor/player appearance consistency, persistence after reload, system preference, keyboard/touch access and unchanged scene artwork/geometry in both themes (R-12).

### T15 — Product UI/UX refinement and localization

See [D9](product-ui.md), [the approved #82 product map and migration](product-map.md), and [#45](https://github.com/rynvaro/loreframe/issues/45). After behavior-preserving T16, #52–#54 established the baseline shell, Studio and Player. #62 completed early real-provider and playable-scene proof. Serial execution is #82 (complete) → #83 → #68 → #63 → #75 → #64 → #65; order is by dependency, not task number. No shell implementation starts until the design is accepted. Reuse existing business owners and renderer; do not build new capabilities in the old presentation. #68 owns asset server contracts, standalone Assets and reusable contextual picker/verified choice components; #63 integrates the components into the new workspace and proves the full real-provider authoring flow without migrating the legacy UI for #68. #75 owns durable initialization server contracts and UI and reuses the permitted avatar picker; #64 consumes these surfaces. No acceptance requirement is removed; production workspace integration checks move to #63 and are repeated in #65. Retire obsolete composition before #65. Close #45 only after all children, real usability/visual acceptance and full regression. #68 is deliberately added product scope, not an additional AC-01–07 assessment requirement. T14 retains final configured-provider delivery.

### T16 — Frontend architecture refactoring

See [D10 frontend architecture](frontend-architecture.md) and #47. Implement the four ordered child issues #48–#51, preserving existing appearance, behavior, wire contracts and tests. Extract API/transport first, then editor domain/head ownership, then session/proposal/history lifecycle, then presentational forms/composition. No new framework, backend changes, product redesign or feature cuts. T16 is a tracking gate; close after all four children merge, ownership review and final combined-main regression before T15.

### T17 — Optional session continuity design

See [session continuity design scope](session-continuity.md) and #66. Decide after T15.7 whether to implement creator history/continuation and coherent saved player progress. Not a dependency of T14. Separate design approval before storage/API changes; current D7 remains authoritative until implementation.

### Integration handoff after T01–T06

The merged foundations ([T01](https://github.com/rynvaro/loreframe/pull/25), [T02](https://github.com/rynvaro/loreframe/pull/26), [T03](https://github.com/rynvaro/loreframe/pull/31), [T04](https://github.com/rynvaro/loreframe/pull/33), [T05](https://github.com/rynvaro/loreframe/pull/32), [T06](https://github.com/rynvaro/loreframe/pull/27)) establish the following implementation handoff. This narrows integration work to the accepted D3–D7 contracts rather than introducing new infrastructure.

- T07 owns the real player dialogue adapter, stable DialogueSessionID, immutable admission snapshot, actual terminal reconciliation and bounded Run/history/event correlation. Extend the narrow dialogue result/error contract only as needed for authoritative Run/message references and safe uncertain-outcome handling; do not duplicate the player gate. Context enrichment preserves request identity, original input, canonical history and tool permissions; enforce cumulative budgets and fail explicitly rather than silently dropping required context.
- T08 owns creator admission and scoped tools, final successful candidate correlation, the shared `work.CreatorProposalFingerprint` and durable request-only lookup before admitting another Run. Persist through WorkService, whose exact-origin lookup and transaction guard own durable uniqueness. Enforce cumulative attempt/history/context budgets. No direct model writes or alternative proposal store.
- T09 owns common strict HTTP DTO/error mapping (phase and call context), aggregate encoded response limits including bounded single-row list exceptions, preview via `player.BuildPageView` and controlled asset serving. Reuse T04 services; avoid SQL in handlers.
- T10 wires a narrow revision reader adapter in composition, the real T07/T08 services and common T09 transport. Complete safe uncertain-outcome reconciliation/cleanup and event/feed references; no duplicate player session registry or retry authority. Before enabling creator debug traces with real credentials, verify redaction of secret-bearing JSON keys and nested serialized tool arguments/results; use a conservative unavailable trace when safe redaction cannot be established. Preserve the existing trace/request bounds and default-off debug setting.
- T11 consumes the merged [chat](../../internal/player/testdata/pageview/chat.json) and [scene](../../internal/player/testdata/pageview/shop.json) golden fixtures and shared appearance design (D3 §8.1/R-12). T12 and T13 retain the exact normalized retry payload, including numeric literal identity where relevant; use one stable request ID for an uncertain delivery, reconcile authoritative state and do not automatically create another Run/session when its retry guarantee has ended. Player message retries include expectedStateSequence and stable Run/message correlation, not sequence alone.
- T14 verifies combined-main local tests, integrated browser flows in both themes, durable restart and cancellation/replay behavior, actual configured provider acceptance and sanitized evidence. Keep unresolved checks visible; no simulated provider success.

### Integration handoff after T01–T09 and T11

The second implementation batch is merged: [T07/#36](https://github.com/rynvaro/loreframe/pull/36), [T08/#37](https://github.com/rynvaro/loreframe/pull/37), [T09/#38](https://github.com/rynvaro/loreframe/pull/38), [T11/#39](https://github.com/rynvaro/loreframe/pull/39). Ten of fourteen scoped tasks are complete at [ce067e5](https://github.com/rynvaro/loreframe/commit/ce067e570b069373e10c0854593a03cdcaae1b4a). The previous handoff remains historical context; use the following merged-contract handoff and calibrated issues for remaining implementation.

On 2026-12-05 the maintainer reported that the combined-main local regression at the `ce067e5` baseline completed without errors: Go build/vet, repeated Go tests, full race tests, lint/web build, Vitest and Playwright. This is maintainer-reported evidence, not independently captured logs. Configured live-provider smoke, session HTTP integration and full product/browser acceptance remain outstanding.

- T10 (#19): compose actual services and shared Axiom Store at the application boundary, preserve the existing player gate and creator durable replay, reuse shared terminal verification/classification, distinguish own-admitted and foreign/unknown uncertain Runs, preserve committed over-budget reply identity, and finish bounded cleanup/reconciliation. Enforce shared total sessions/concurrent Runs/attempts plus conservative global and per-session retention accounting, including failed/uncertain Runs; 4 MiB per Run is only a reservation estimate. Complete safe session DTO/error/feed/trace mapping and shared redaction for keys and nested fields before any real-credential trace exposure. Serve the built UI through the same loopback Go service under the existing outer Host guard and write Origin checks; preserve typed unknown API errors. No duplicate registry, canonical transcript, compaction or scheduler.
- T12 (#21): real workbench replaces fixture-only product entry; reuse actual work/session API and T11 renderer/theme. Validate actual preview envelope source identity, preserve exact frozen retry payload and dirty edit buffer, and establish a thin common API client and application shell for T13. Never manufacture a revision ID or apply a proposal without approval.
- T13 (#22): consume the merged session DTOs and shared client/shell/renderer. Keep exact saved revision and creation/operation replay identity; reconcile current view and committed feed using stable Run/message/event references, not sequence alone. Respect typed uncertainty/capacity/cleanup and trace policy; preserve state and pending requests across appearance changes.
- T14 (#23): rerun final combined-main regression, verify real single-service startup/restart and all AC-01–07 with actual editor, actual creator tools and character model, approved art and sanitized trace evidence. Deliver runnable instructions, concise architecture explanation/diagram, two tradeoffs and extension example. No mocked real-provider acceptance.

### Final T10 contract handoff (after T01–T11)

The T10 [PR #41](https://github.com/rynvaro/loreframe/pull/41) is merged at [3caffb3](https://github.com/rynvaro/loreframe/commit/3caffb3e7c9b6057bdcfb1ed83298ecaecd70840). Its Git tree was independently verified identical to reviewed head `61fffd7`. The PR reports 513 Go tests, scoped agent/admission/player/httpapi race checks, 95 Vitest tests, 9 Playwright tests, build/vet/lint and 22+9 actual-binary/SQLite/fake-provider startup and restart smoke checks passing. Separately, the maintainer reported on 2026-12-05 that the requested post-merge regression on main `3caffb3` completed without errors: Go build/vet, `go test ./... -count=3`, `go test -race ./...`, lint, production web build, Vitest and Playwright. This is maintainer-reported execution evidence; raw logs were not independently captured and the reviewer did not rerun the commands. Configured real-provider and integrated product acceptance remain T14.

Use the final T10 handoff in the remaining linked issues, not the historical pending-T10 descriptions above. The concrete wire authority is the merged `internal/httpapi/sessions.go` and `internal/httpapi/testdata/session-{success,error,feed}.json`, together with T09 preview fixtures.

- T12 (#21): use stable creation/message request IDs and exact frozen retry payloads. A `proposal_saved` acknowledgement reply is optional; durable replay may succeed after the process-local session disappears and returns the current authoritative proposal status. `no_valid_candidate` is HTTP 422, not a successful answer. Reuse the thin same-origin typed client and renderer, preserve dirty buffers and do not fabricate replies.
- T13 (#22): action/message requests explicitly include `expectedStateSequence`, including zero. The committed feed already includes the opening; follow `nextCursor` and assemble chunks by MessageID + chunk index (omitted index means zero), not RunID alone. Use authoritative feed and error Run references to distinguish committed oversized replies from failed output-limit Runs. Trace provider requests are paginated; honor debug-off/unavailable and deduplicate repeated turn metadata. Do not reset pending operations or session on theme changes.
- T14 (#23): distinguish actual-binary fake-provider smoke from real configured model and integrated product acceptance; rerun final full local regression and startup/restart, verify actual conditional worldbook hit/miss via sanitized character request traces, and preserve all AC-01–07/delivery requirements. Creator detailed traces are disabled; use actual tool/proposal outcomes instead.

## 4. Execution order and parallel work

Suggested readiness waves (not effort or delivery estimates):

| Wave | Tasks | Reason |
| --- | --- | --- |
| 1 | T01 | Establish toolchain and reproducible build. |
| 2 | T02, T06 | Independent domain work and early dependency/provider verification. |
| 3 | T03, T05 | Authoring changes and gameplay consume the same domain contract. |
| 4 | T04, T07, T11 | Storage, dialogue and UI renderer have their respective prerequisites. |
| 5 | T08, T09 | Creator integration and work HTTP use completed foundations. |
| 6 | T10 | Integrate session APIs and authoritative outcomes. |
| 7 | T12, T13 | Independent editor/player controllers reuse common API/renderer. |
| 8 | T16.1 → T16.2 → T16.3 → T16.4 | Behavior-preserving frontend ownership refactor; T16 regression gate. |
| 9 | T15.1 → T15.2 → T15.3 → T15.4 → T15.8 → T15.9 → T15.4a → T15.5 → T15.4b → T15.6 → T15.7 | Product presentation, real creator reliability, contextual authoring and task-based usability acceptance. |
| 10 | T14 | Real end-to-end product acceptance. |

The readiness waves describe dependency constraints, not mandatory concurrency. Contract-only parallelism is allowed for T11 after T05's reviewed view contract and for the manual portion of T12 after T09. After the four merged integration PRs, the maintainer chose serial execution T10 → T12 → T13 → T14 to avoid shared-contract drift. Each task syncs with merged main, implements, verifies and passes review before the next starts. That original execution choice did not add dependency edges. The proposed D9/D10 refinements explicitly add T16 and T15 gates and their ordered child dependencies before T14.

## 5. Verification strategy

Unit tests: work model, conditions, operations/diff, matcher and atomic action execution; deterministic and independent of provider/network. Integration tests: real temporary SQLite, actual pinned Axiom with fake HTTP endpoint, provider payload inspection, terminal/fault/race and API contract tests. Browser tests: responsive layout, editing, approval, version playback, navigation and state. Opt-in real-provider smoke/acceptance separately from the deterministic local verification suite.

Use applicable go test ./..., go test -race ./..., go vet ./..., go build ./..., TypeScript checking, component tests and production frontend build. Provide reproducible commands in T01 and extend them as tests land. Record actual results and untested paths in each PR; do not claim a passing test from review alone. Do not require live keys for standard local verification. No GitHub Actions or hosted CI dependency; maintainers verify actual PR evidence, and may rerun the same local commands.

## 6. Issue and PR workflow

Each implementation issue includes Objective, Scope, Dependencies (actual issue links after creation), Design References, Acceptance Criteria, Verification and Non-goals. PRs link the issue, include relevant tests and necessary documentation, and require maintainer review before merge. Keep normal implementation decisions local to the task; only material changes to accepted data/API/ownership contracts require renewed design review. Do not initiate implementation before acceptance of this design baseline.

## 7. Final acceptance and scope

| Scenario | Required evidence |
| --- | --- |
| AC-01 | Initial work created in actual editor, saved and played with real model. |
| AC-02 | AI adds room, entry and action; approved revision supports chat → scene → action → chat with correct state/history. |
| AC-03 | AI replaces button with hotspot, same action ID and full mobile-width flow. |
| AC-04 | Independent conditional lore change; matched/missed actual provider messages; final version combines edits. |
| AC-05 | Invalid/stale change rejected, prior playable revision intact, corrected proposal applied. |
| AC-06 | Reopen and edit final work; independently play historical versions. |
| AC-07 | Independent Quiet Bookshop fixture runs through same platform without story-specific logic. |

Defer all previously excluded functionality. Single-user loopback deployment with bounded transient sessions, not a public production multi-tenant service. No durable dialogue recovery, dynamic plugin framework, RAG, autonomous NPC, arbitrary code execution or distributed services.

## 8. Final consistency and implementation gates

The design documents were reviewed for the main ownership and data contracts, requirement/check coverage and dependency planning. Creator API session identity is the host-generated Axiom SessionID, so a persisted proposal can be found directly by source_session_id plus request_id after restart; player session identity remains distinct from its dialogue identity. Session creation idempotency is explicitly bounded by retained process-local creation records; closing never resurrects an old session. Exact Go/TypeScript DTOs, SQLite migration SQL, provider schema and enforceable cumulative budgets are implementation deliverables, not additional speculative design stages. PR #1 established the accepted baseline; scoped follow-up refinements are tracked separately, without a new design stage. The cross-document contract pass aligns session closing, request identity, proposal outcomes, preview selection and work/asset references. Local verification replaces hosted CI. Implementation verification and final rendered-diagram inspection remain outstanding.

T01–T13, T16 and T15.1–T15.3 are merged at baseline b8549ca. #62 is now closed. T15.8 is complete (PR #84). Remaining serial execution: T15.9 → T15.4a → T15.5 → T15.4b → T15.6 → T15.7 → T15 acceptance → T14. T17 is an optional design gate, not an added delivery dependency. Track current execution and verification in the linked issues and reviewed PRs, and use the roadmap for aggregate progress. Do not interpret completed task scope as passing all cross-layer checks.

Serial verification: test final reviewed PR head and compare exact base/head and merged tree. Reuse identical-tree results only with unchanged build inputs and no commit-sensitive artifact difference. Rerun when these differ and for integrated T15/T14 gates. Record evidence and limitations; real-provider acceptance cannot be inferred from fake tests.
