# Roadmap

Status: T01–T13 and T16 merged; product implementation through #112 is available. T15 remains open: #83, #68, #75 and #64 are closed; #63, #65 and #45 remain open. T14/#23 remains final real-provider acceptance and delivery. T17 is optional and not a delivery dependency.

## Milestone 0 — design baseline

- [x] Confirm [product requirements](requirements.md), initial scope and acceptance scenarios.
- [x] Review D2 [domain model](domain-model.md): authored resources, version/state boundaries, shared conditions, action effects and change invariants. Cross-module contract review remains part of the overall design gate.
- [x] Review D3 [renderer design](design/renderer.md): layout/component contracts, PageView, asset geometry, state binding and preview reuse.
- [x] Review D4 [player runtime design](design/player-runtime.md): session lifecycle, action atomicity, sequence, idempotency, concurrent admission and dialogue boundary.
- [x] Review D5 [work editor design](design/work-editor.md): editing state, shared operations, candidate validation, diff, approval, preview and revision lifecycle.
- [x] Review D6 [AI integration](design/ai-integration.md): scoped tools, context projection, provider inspection, shared Store lifecycle, public tool errors and terminal reconciliation.
- [x] Review D7 [persistence and API](design/persistence-api.md): schema, atomic repository operations, durable retries, session API, assets, bounds and deployment.
- [x] Review D8 [implementation plan](design/implementation-plan.md): recommended engineering layout, fourteen scoped tasks, dependency order, acceptance mapping and verification strategy.
- [x] Reconcile remaining cross-document contracts and align the roadmap/implementation tasks; use local verification, not GitHub Actions.
- [x] Accept and merge the D1–D8 design baseline (PR #1).
- [x] Resolve scoped design review follow-ups #2–#7 in [PR #8](https://github.com/rynvaro/loreframe/pull/8).
- [ ] Complete remaining rendered-diagram inspection (non-blocking documentation quality check).
- [x] Confirm Go + React/TypeScript + SQLite and Axiom source-inspection baseline effbb06. Actual dependency pin/build (T01) and combined-main regression/provider verification (T06) are implementation tasks, not design-merge prerequisites.
- [x] Establish all fourteen [implementation issues](design/implementation-plan.md#3-dependency-based-work-breakdown) with prerequisite links.

The [implementation plan](design/implementation-plan.md#3-dependency-based-work-breakdown) is the authoritative task-to-Issue mapping and dependency reference. The milestones below are integration/acceptance gates, not serial implementation barriers. The [issue backlog](https://github.com/rynvaro/loreframe/issues) tracks execution. Implementation is authorized and underway. Merged task PRs are evidence of scoped implementation, not a claim of integrated acceptance.

## Implementation foundation — T01 and T06

- [x] [T01 / #9](https://github.com/rynvaro/loreframe/issues/9): initialize reproducible Go/React project, dependency pin, configuration, Makefile and local build/test/lint commands. No GitHub Actions or hosted CI.
- [x] [T06 / #15](https://github.com/rynvaro/loreframe/issues/15): pinned Axiom foundation, fake-provider contracts and scoped resource-limit verification merged.
- [x] Intermediate combined-main deterministic regression, maintainer-reported at `ce067e5` (2026-12-05).
- [ ] Configured live-provider smoke and final integrated verification; do not infer live success from fake-provider tests.

## Milestone 1 — work definition and revision repository (T02–T04)

Related implementation issues: [T02 / #11](https://github.com/rynvaro/loreframe/issues/11), [T03 / #12](https://github.com/rynvaro/loreframe/issues/12), [T04 / #13](https://github.com/rynvaro/loreframe/issues/13).

- [x] Strict domain decoding/validation, seed fixture, work service create/reopen and manual edit using shared operations (package-level implementation).
- [x] SQLite snapshots, optimistic head checks, durable request identity and same-work constraints; T04 verifies the repository-level S-01–08 and S-13 contracts (T02 also checks work-schema compatibility and S-09 assets). Full S-14 creator retry/restart verification belongs to T08/T10; S-10–12 and remaining end-to-end checks are integration gates, not prerequisites of this independent milestone.
- [x] Package-level tests for invalid references, missing targets, stale base, unknown types and atomic failure are included in merged PRs.
- [ ] Verify the work/editor/API paths against the integrated application.

Gate: independent work data can be created, reopened, inspected and edited without model or frontend code changes.

## Milestone 2 — playable runtime (T05, T11; API/UI integration in T09/T10/T13)

Related implementation issues: [T05 / #14](https://github.com/rynvaro/loreframe/issues/14), [T11 / #20](https://github.com/rynvaro/loreframe/issues/20), [T09 / #18](https://github.com/rynvaro/loreframe/issues/18), [T10 / #19](https://github.com/rynvaro/loreframe/issues/19), [T13 / #22](https://github.com/rynvaro/loreframe/issues/22).

- [x] Chat and scene layouts and component registry (T11).
- [x] Start play at a selected saved revision through the actual session API (T10).
- [x] Connect the actual player UI (T13).
- [x] Server-side action execution, state/events and PageView projection (T05).
- [x] Shared renderer, normalized mobile hotspots, appearance and renderer-level unit/browser checks (T11).
- [ ] Integrated state/event feedback and navigation; complete R-01–12 at the product layer.
- [ ] Preserve dialogue identity across navigation; test same action bound to button and hotspot, duplicate request and stale state; verify runtime checks P-01 through P-17 as applicable, including concurrency and bounded session lifecycle. Axiom-dependent checks complete in model integration.

Gate: a fixture is playable, including a full chat-to-scene-to-chat sequence with shared state, using deterministic test dialogue until real provider integration.

## Milestone 3 — Axiom integration and context (T06, T07, T10)

Related implementation issues: [T06 / #15](https://github.com/rynvaro/loreframe/issues/15), [T07 / #16](https://github.com/rynvaro/loreframe/issues/16), [T10 / #19](https://github.com/rynvaro/loreframe/issues/19).

- [ ] Real adapter smoke test: text, tool invocation, multiple turns, failure and usage if reported.
- [x] Compose creator and character services with distinct session IDs, shared Store with SessionDeleter, scoped tools and PublicError, including last-attempt correlation and safe terminal reconciliation (T10).
- [ ] Complete remaining AI-01 through AI-16 checks at the integrated product/real-provider layer.
- [x] ContextModel with state snapshot, deterministic worldbook matching and per-invocation trace (T06/T07). T10 exposes bounded player trace metadata and opt-in provider request bodies with fail-closed redaction; creator detailed traces remain disabled.
- [x] Agent-layer fake-provider verification: outgoing payload, matched vs unmatched lore, canonical history, call/result ordering and terminal error behavior (T06–T08).
- [x] Session API integration, uncertain-outcome reconciliation and bounded shared admission/cleanup (T10), verified against fake-provider HTTP and SQLite in PR #41.
- [ ] Verify real model chat, action, return to chat, and response that uses state and dialogue history. Capture actual sanitized outgoing messages.

Gate: provider-driven dialogue and context inspection work; no changes to Axiom Core required unless concrete evidence demonstrates a gap.

## Milestone 4 — AI editing and approval (T08–T10, T12)

Related implementation issues: [T08 / #17](https://github.com/rynvaro/loreframe/issues/17), [T09 / #18](https://github.com/rynvaro/loreframe/issues/18), [T10 / #19](https://github.com/rynvaro/loreframe/issues/19), [T12 / #21](https://github.com/rynvaro/loreframe/issues/21).

- [x] Creator tools locate pinned saved resources and stage typed candidate changes (T08).
- [ ] Display affected resources, server-side diff, validation report and approval/rejection.
- [x] Work service and HTTP proposal apply/reject, optimistic revision check and atomic transaction preserving prior playable revisions (T04/T09).
- [x] Actual editor approval workflow implemented (T12); integrated acceptance remains T14.
- [ ] Validate candidate errors, rejected/stale proposal, no candidate on failed Run, duplicate apply, and corrected proposal; verify remaining editor checks E-06 through E-15, including shared preview and historical play.

Gate: author adds a scene and interaction, subsequently moves its binding without replacing the action, and adds/updates conditional worldbook data using natural-language instructions with actual model tool calls.

## Frontend architecture gate — T16

Tracking issue [T16 / #47](https://github.com/rynvaro/loreframe/issues/47); see [D10](design/frontend-architecture.md). Review PR #46 first. Each child was separately reviewed and merged; final T16 combined-main regression was reported in PR #59.

- [x] [T16.1 / #48](https://github.com/rynvaro/loreframe/issues/48) — API and transport boundaries.
- [x] [T16.2 / #49](https://github.com/rynvaro/loreframe/issues/49) — Editor domain, draft and head coordinator.
- [x] [T16.3 / #50](https://github.com/rynvaro/loreframe/issues/50) — Creator/proposal/history and play-entry lifecycle.
- [x] [T16.4 / #51](https://github.com/rynvaro/loreframe/issues/51) — Forms and composition, final behavior-preserving regression.

Gate: all children merged and verified, one owner per invariant; T15 may start only after T16 closes.

## Product refinement gate — T15

Related issue: [T15 / #45](https://github.com/rynvaro/loreframe/issues/45). See [D9](design/product-ui.md) and the [#82 product map and SVG review set](design/product-map.md). Current sequence follows #45.

- [x] [T15.1 / #52](https://github.com/rynvaro/loreframe/issues/52) — Application shell, routes, gallery and localization foundation.
- [x] [T15.2 / #53](https://github.com/rynvaro/loreframe/issues/53) — Creator Studio presentation and safe Markdown.
- [x] [T15.3 / #54](https://github.com/rynvaro/loreframe/issues/54) — Immersive player, localization completion and integrated visual acceptance.
- [x] [T15.4 / #62](https://github.com/rynvaro/loreframe/issues/62) — Actual Creator editing/early playable scene proof, including same-action mobile hotspot follow-up. Closed; retain Issue evidence.
- [x] [T15.8 / #82](https://github.com/rynvaro/loreframe/issues/82) — Review product map, light SVGs, presentation migration and scoped asset contract; design only.
- [x] [T15.9 / #83](https://github.com/rynvaro/loreframe/issues/83) — Implement the reviewed [shared visual system](design/visual-system.md) and application shell.
- [x] [T15.4a / #68](https://github.com/rynvaro/loreframe/issues/68) — Implement [D11](design/asset-library.md) scoped catalog, upload/generation, standalone library and reusable tested contextual picker/grounded choice components.
- [ ] [T15.5 / #63](https://github.com/rynvaro/loreframe/issues/63) — Migrate AI-first existing-work workspace, contextual editing and versions; connect #68 picker and verified AI choices; prove production end-to-end flow.
- [x] [T15.4b / #75](https://github.com/rynvaro/loreframe/issues/75) — Implement [durable story drafts and new/resume initialization](design/story-initialization.md), backend and UI.
- [x] [T15.6 / #64](https://github.com/rynvaro/loreframe/issues/64) — Guided operations, contextual preview and inline validation using the #68 picker and existing owners.
- [ ] [T15.7 / #65](https://github.com/rynvaro/loreframe/issues/65) — Hands-on usability rehearsal from AI/manual story initialization, actual product visual-quality review and integrated acceptance.
- [ ] Maintainer visual/usability acceptance and full regression before T14.

Historical baseline: PR #61 reported 256 Vitest, 33 Chromium, Go/build/race and binary startup at reviewed `582c521` (same merged tree). #62 later closed the early real-provider scene gate; see that Issue and #81 for evidence rather than reinterpreting earlier budget symptoms. Design gate #82 is complete (PR #84); retire obsolete presentation before #65. Dynamic media and style choice in #68 are chosen product refinements, not additional original assessment requirements. #23 still requires actual final configured-provider evidence.

### Current delivery baseline (2026-12-07)

The shell (#86), asset library (#87–#91), Studio workspace (#93/#94/#103),
draft initialization (#96/#98–#100/#106), guided editing (#101/#102),
Creator activity (#107/#108), retrieval improvements (#110/#111) and
standalone release (#112) are merged. Issue state confirms #83, #68, #75 and
#64 are closed; #63 is still open. #112 reports Linux amd64 empty-directory
startup, frontend/assets, SQLite restart, and tagged Go checks passing.
These are PR-reported checks; the complete integrated regression and
acceptance gates are not marked passed here. See the
[evaluation guide](evaluation-guide.md).

## Optional session continuity — T17

- [ ] [T17 / #66](https://github.com/rynvaro/loreframe/issues/66) — [Design scope](design/session-continuity.md) for creator history/continuation and player save/resume. Decide after T15.7; no mandatory dependency of T14. Current D7 process-local sessions remain unchanged until separately approved implementation.

## Milestone 5 — end-to-end demo (T14 after T15)

Related implementation issues: [T14 / #23](https://github.com/rynvaro/loreframe/issues/23), [T12 / #21](https://github.com/rynvaro/loreframe/issues/21), [T13 / #22](https://github.com/rynvaro/loreframe/issues/22).

- [ ] Initial work: create and play chat-only revision.
- [ ] Scene revision: add distinct scene, entry and action through AI; approve and play.
- [ ] Local revision: move button to hotspot while retaining action ID; approve and repeat full flow.
- [ ] Lore revision: add/update independent conditional entry; prove matching and non-matching payloads; final version includes both edits.
- [ ] Show failure recovery and playable older versions; reopen final work and edit a page/entry.
- [ ] Demonstrate both layouts at phone width and both appearance modes (R-12); add setup/config/verification guide and architecture summary with design tradeoffs and new-scene extension example.
- [ ] Record actual end-to-end play and edit evidence; redact credentials and private content.

Local verification through reproducible Makefile targets and PR evidence (no GitHub Actions): deterministic domain/transaction/runtime tests; Axiom integration with fake provider; browser tests for mobile navigation, approval, historical revision and state; one configured real-provider manual or opt-in integration run. No fabricated success from mocks. SSE is optional polish unless required by real usage; final results remain authoritative.

## Current integration gate (after T01–T13)

The T10 [PR #41](https://github.com/rynvaro/loreframe/pull/41) is merged at [3caffb3](https://github.com/rynvaro/loreframe/commit/3caffb3e7c9b6057bdcfb1ed83298ecaecd70840). Its Git tree was independently verified identical to reviewed head `61fffd7`. The PR reports 513 Go tests, scoped agent/admission/player/httpapi race checks, 95 Vitest tests, 9 Playwright tests, build/vet/lint and 22+9 actual-binary/SQLite/fake-provider startup and restart smoke checks passing. Separately, the maintainer reported on 2026-12-05 that the requested post-merge regression on main `3caffb3` completed without errors: Go build/vet, `go test ./... -count=3`, `go test -race ./...`, lint, production web build, Vitest and Playwright. This is maintainer-reported execution evidence; raw logs were not independently captured and the reviewer did not rerun the commands. Configured real-provider and integrated product acceptance remain T14.

T12 [#43](https://github.com/rynvaro/loreframe/pull/43) and T13 [#44](https://github.com/rynvaro/loreframe/pull/44) are merged. The T13 reviewed and merged trees match; PR reports 213 Vitest and 17 Chromium cases, Go test/vet and build passing. The maintainer reported combined-main regression passed at b177a06; no independent logs or live-provider acceptance. Current remaining acceptance: #63 (implementation merged in #93/#94/#103, issue still open) → #65 → [T15/#45](https://github.com/rynvaro/loreframe/issues/45) acceptance → [T14/#23](https://github.com/rynvaro/loreframe/issues/23). T14 verifies AC-01–07 with real models and actual Creator Studio and Player Experience demo flows. No history compaction or additional infrastructure required.

## Deferred

Durable Axiom Run recovery, generic pause/resume, Context Hook, history compression, RAG, MCP, multiple-agent scheduling, arbitrary UI code, generic expression DSL, multiplayer, auth/billing/hosting, and production observability. Reassess after the first vertical slice. Before public deployment, add authentication, authorization, isolation, security and privacy controls.

Serial merges may reuse full final-head test evidence when reviewed and merged trees and build inputs match. Repeat integrated acceptance at T15/T14 and rerun whenever these conditions fail. No fake-provider substitute for real creator/player acceptance.
