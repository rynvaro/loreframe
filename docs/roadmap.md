# Roadmap

Status: proposed. The implementation milestones below are provisional until the design baseline and dependency-based task breakdown are reviewed. Priorities are dependency order, not delivery commitments. Keep design review separate from implementation and use small Issues/PRs. No Axiom Vision expansion is a prerequisite.

## Milestone 0 — design baseline

- [x] Confirm [product requirements](requirements.md), initial scope and acceptance scenarios.
- [x] Review D2 [domain model](domain-model.md): authored resources, version/state boundaries, shared conditions, action effects and change invariants. Cross-module contract review remains part of the overall design gate.
- [x] Review D3 [renderer design](design/renderer.md): layout/component contracts, PageView, asset geometry, state binding and preview reuse.
- [x] Review D4 [player runtime design](design/player-runtime.md): session lifecycle, action atomicity, sequence, idempotency, concurrent admission and dialogue boundary.
- [x] Review D5 [work editor design](design/work-editor.md): editing state, shared operations, candidate validation, diff, approval, preview and revision lifecycle.
- [x] Review D6 [AI integration](design/ai-integration.md): scoped tools, context projection, provider inspection, shared Store lifecycle, public tool errors and terminal reconciliation.
- [x] Review D7 [persistence and API](design/persistence-api.md): schema, atomic repository operations, durable retries, session API, assets, bounds and deployment.
- [x] Review D8 [implementation plan](design/implementation-plan.md): recommended engineering layout, fourteen scoped tasks, dependency order, acceptance mapping and verification strategy.
- [ ] Complete final cross-document/diagram review and accept the design PR before implementation.
- [ ] Confirm Go + React/TypeScript + SQLite and pin a verified Axiom revision (currently source-inspection baseline effbb06; combined-main regression and real integration outstanding).
- [ ] Establish small implementation issues after the design PR is accepted.

The [implementation plan](design/implementation-plan.md) is the task-level reference (T01–T14); the milestones below are integration/acceptance gates, not serial implementation barriers. Create actual linked issues after design acceptance.

## Milestone 1 — work definition and revision repository

- [ ] Strict domain decoding/validation, seed fixture, create/reopen and manual edit using shared operations; verify relevant E-01 through E-05 checks.
- [ ] SQLite snapshots, optimistic head checks, durable request identity and same-work constraints; verify S-01 through S-14 as applicable across implementation milestones.
- [ ] Test invalid references, missing targets, stale base, unknown types and atomic failure.

Gate: independent work data can be created, reopened, inspected and edited without model or frontend code changes.

## Milestone 2 — playable runtime

- [ ] Start play at any selected revision; implement chat and scene layouts and component registry.
- [ ] Server-side action execution and PageView projection, normalized mobile hotspots, state/event feedback and navigation; verify renderer checks R-01 through R-11 as applicable.
- [ ] Preserve dialogue identity across navigation; test same action bound to button and hotspot, duplicate request and stale state; verify runtime checks P-01 through P-17 as applicable, including concurrency and bounded session lifecycle. Axiom-dependent checks complete in model integration.

Gate: a fixture is playable, including a full chat-to-scene-to-chat sequence with shared state, using deterministic test dialogue until real provider integration.

## Milestone 3 — Axiom integration and context

- [ ] Real adapter smoke test: text, tool invocation, multiple turns, failure and usage if reported.
- [ ] Compose creator and character services with distinct session IDs, shared Store with SessionDeleter, scoped tools and PublicError; verify AI-01 through AI-16 as applicable, including last-attempt correlation and safe terminal reconciliation.
- [ ] Implement ContextModel with state snapshot, deterministic worldbook matching and per-invocation trace.
- [ ] Verify against fake model/HTTP endpoint: outgoing payload, matched vs unmatched lore, no injected-history leakage, unchanged call/result ordering, cancellation/error behavior.
- [ ] Verify real model chat, action, return to chat, and response that uses state and dialogue history. Capture actual sanitized outgoing messages.

Gate: provider-driven dialogue and context inspection work; no changes to Axiom Core required unless concrete evidence demonstrates a gap.

## Milestone 4 — AI editing and approval

- [ ] Creator tools locate draft resources and stage typed candidate changes.
- [ ] Display affected resources, server-side diff, validation report and approval/rejection.
- [ ] Apply with optimistic revision check and atomic transaction. Preserve prior playable revisions.
- [ ] Validate candidate errors, rejected/stale proposal, no candidate on failed Run, duplicate apply, and corrected proposal; verify remaining editor checks E-06 through E-15, including shared preview and historical play.

Gate: author adds a scene and interaction, subsequently moves its binding without replacing the action, and adds/updates conditional worldbook data using natural-language instructions with actual model tool calls.

## Milestone 5 — end-to-end demo

- [ ] Initial work: create and play chat-only revision.
- [ ] Scene revision: add distinct scene, entry and action through AI; approve and play.
- [ ] Local revision: move button to hotspot while retaining action ID; approve and repeat full flow.
- [ ] Lore revision: add/update independent conditional entry; prove matching and non-matching payloads; final version includes both edits.
- [ ] Show failure recovery and playable older versions; reopen final work and edit a page/entry.
- [ ] Demonstrate both layouts at phone width; add setup/config/verification guide and architecture summary with design tradeoffs and new-scene extension example.
- [ ] Record actual end-to-end play and edit evidence; redact credentials and private content.

Tests: deterministic domain/transaction/runtime tests; Axiom integration with fake provider; browser tests for mobile navigation, approval, historical revision and state; one configured real-provider manual or opt-in integration run. No fabricated success from mocks. SSE is optional polish unless required by real usage; final results remain authoritative.

## Deferred

Durable Axiom Run recovery, generic pause/resume, Context Hook, history compression, RAG, MCP, multiple-agent scheduling, arbitrary UI code, generic expression DSL, multiplayer, auth/billing/hosting, and production observability. Reassess after the first vertical slice. Before public deployment, add authentication, authorization, isolation, security and privacy controls.
