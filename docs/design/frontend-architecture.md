# D10 — Frontend architecture refactoring (T16)

Status: proposed for review in [PR #46](https://github.com/rynvaro/loreframe/pull/46). Tracking issue [T16 / #47](https://github.com/rynvaro/loreframe/issues/47). T01–T13 are merged at `b177a06`; the maintainer reported combined-main regression passed. D10 refines the frontend implementation boundaries of D3, D5 and D8, without changing their behavior contracts. Complete T16 before [D9 / T15 product UI](product-ui.md); T14 remains final acceptance.

## 1. Motivation and constraints

The existing editor Workbench is about 2,117 lines, PropertyForms 1,433, editor/api 1,116, and AssistantPanel 601. Line count is a symptom rather than the design criterion: work selection, dirty/invalid buffers, revision/head admission, proposal recovery and session departure share a component lifetime. The independent PlayerController (about 258 lines) already demonstrates a more testable ownership boundary. T15 will change routes, layouts and locale; these must not become new owners of business state.

Preserve all existing D1–D8 contracts, backend authority, API payloads, exact retry identities, user-visible behavior, and regression assertions. Do not remove features, invent new wire contracts, introduce Redux/Zustand or a generic event bus, or move the whole Workbench into a giant hook/class. No backend or Axiom refactoring. No route, visual, copy or localization change in T16.

## 2. Target architecture

![Frontend ownership boundaries](../assets/frontend-architecture.svg)

Arrows describe dependency direction, not additional runtime infrastructure. React renders controller snapshots and dispatches user intents. Domain commands own mutation and recovery; the server remains authoritative for saved data, play state and committed history. The application composition boundary owns navigation/lifetime and global display preferences in T15; T16 prepares the existing behavior without new routes.

| Boundary | Owns | Must not own |
| --- | --- | --- |
| Application composition (T15) | Route transitions, controller lifetime, theme/locale | Draft, proposal or game mutation decisions |
| Studio presentation | Forms, navigation display, preview, proposal UI, assistant chat | Duplicated domain state or direct competing head writes |
| Editor domain/controller | Work generation, selected saved head, draft base, buffer/validity, exclusive head coordinator, selection/recovery guards | DOM, JSX, appearance, translations or storage implementation |
| Creator and proposal/history controllers | Creator conversation identity, frozen operations, proposal/history reads and presentation-independent commands | A second head lock, independent saved-head authority, implicit approval |
| Play entry lifecycle | Deliberate creation, retained request identity, departure and cleanup | Game rules, committed feed or editor draft |
| PlayerController/feed | Existing gameplay commands, authoritative reconciliation, committed feed and trace correlation | Editor domain, route decisions, appearance/locale |
| API | DTOs, transport, typed errors, endpoint methods, frozen serialization | UI state, generic recovery policy, business admission |
| Renderer | PageView rendering, geometry, activation intents | HTTP, saved head mutation, game rules |
| Shared UI/lifecycle primitives | Concrete reusable capabilities | Unrelated domain state or speculative common interfaces |

Suggested organization (filenames and exact module granularity remain implementation decisions; no empty scaffolding):

```text
web/src/
  api/                       # shared transport/contracts/client facade
  editor/
    domain/                  # pure draft/head/selection/guard rules
    controllers/             # workbench, creator, proposal/history orchestration
    components/              # composition and resource forms
  player/                    # existing controller/feed/contracts/UI
  renderer/                  # unchanged projection/rendering
  shared/
    session/                 # only genuinely reusable lifecycle primitives
  app/                       # T15 route composition and providers
  i18n/                      # T15 platform chrome
```

Existing editor/ and player/ paths may remain where moving files adds no boundary benefit; the Studio product name does not force a rename. Keep API DTO ownership with the API boundary and domain-owned intent types with their consumers. Compatibility re-exports may ease staged migration, but the final player cannot depend on editor-owned API. Avoid circular imports; controllers accept narrow typed dependencies and expose stable snapshots/commands. UI-only focus, field display, disclosure and scroll state can stay local; draft buffer, validity affecting admission and uncertain outcomes cannot.

## 3. State ownership and transitions

### Workbench head authority

One editor coordinator per open work controls the synchronous admission token, generation, saved head, pinned draft base and head-recovery state. Keep the existing semantics, not a second lock.

- A command checks generation and admission, acquires an identity token synchronously before its first await, and captures the exact request and pinned base. Save/apply/reject/restore/reload respect the same authority. Release only the matching token; hand it through the authoritative post-mutation reads.
- Distinguish idle/unknown outcome/sync-required, and preserve the frozen original scope and payload. Successful mutation with failed GET is not an unknown POST; block further mutations until canonical head/proposal synchronization. Same-ID recovery or explicit abandonment follows existing policy; abandonment requires synchronization, not rollback or invented success. A competing or stale completion cannot overwrite newer state.
- Draft edits derive from the pinned base, including cancellation of locally added resources. No silent rebase, invalid-only discard on navigation, or loss of raw numeric input. Selection changes use scoped generations; late proposal fetches cannot steal ownership of a pending recovery. Keep confirmation and dirty/unknown departure policy in the domain command boundary; the UI supplies confirmation decisions, not a competing policy.

### Session authority

- Creator controller owns one conversation/session and pending creation/send identities; it obtains the current-head admission decision from the editor coordinator immediately before dispatch, including after awaits. Proposal/history controllers delegate head commands and recovery to that coordinator; they never invent a second mutation authority.
- Play entry owns start/close/departure; PlayerController owns gameplay after successful creation. Preserve exact frozen creation identity under StrictMode, explicit pending/unknown departure, cancelled departure, late-known-ID cleanup, typed missing/expired close success, retryable cleanup failures, and no dispatch after departure. Do not treat busy, session_closed, cleanup_failed or outcome_unavailable as confirmed absence. A missing session does not authorize auto-recreation.
- Do not force creator/play into a generic identical state machine. Reuse only proven identity/lifetime/cleanup primitives. Preserve PlayerController's synchronous operation exclusion, exact expectedStateSequence (including zero), authoritative session/feed paging, Run/message/chunk correlation, capacity recovery and no duplicate committed dialogue.
- React adapters subscribe/unsubscribe without resetting domain objects on ordinary render, theme or language changes. Route composition in T15 must deliberately decide departure and retain the cleanup owner until a known terminal result or explicit abandonment. Do not create sessions as incidental effects of preference changes. D9 defines the T15.1 distinction between read-only direct entry/reload and explicit Start/Restart, controlled navigation guards, and best-effort browser unload. The T16 extraction preserves current behavior; route integration and the narrow Go static-shell routing change belong only to T15.1.

## 4. Incremental migration and review gates

| Task | Scope | Required predecessor |
| --- | --- | --- |
| [T16.1 / #48](https://github.com/rynvaro/loreframe/issues/48) | Shared API/transport and type boundaries; exact wire/frozen serialization | T12/T13; reviewed D10 |
| [T16.2 / #49](https://github.com/rynvaro/loreframe/issues/49) | Workbench domain, draft and head coordinator; thin React adapter | T16.1 |
| [T16.3 / #50](https://github.com/rynvaro/loreframe/issues/50) | Creator, proposal/history, reusable play-entry lifecycle | T16.2 |
| [T16.4 / #51](https://github.com/rynvaro/loreframe/issues/51) | Resource forms and presentation composition; integration regression | T16.3 |

T16.1 retains a single client facade and current behavior. T16.2 moves ownership atomically: until T16.3, existing panels call the single coordinator via adapter callbacks rather than maintaining independent copies. T16.3 moves panel orchestration without changing public behavior. T16.4 composes the same UI, isolates forms by resource responsibility and removes unnecessary transitional adapters. Review each child at exact head, merge and verify combined main before starting the next. T16 #47 is a tracking gate, not a fifth implementation PR. Close only after the final regression and module-boundary review. T15 #45 follows through its own children #52–#54.

## 5. Verification

Retain existing frontend/browser test assertions, including the 213 Vitest and 17 Chromium cases reported at T13 (counts may increase). New deterministic controller tests should prove synchronous admission, postcommit GET failure, delayed/stale completions, pinned draft/invalid numeric buffers, same-request retry, explicit departure, creation cancellation/late cleanup and capacity/fenced reconciliation. Do not replace behavioral assertions with mocks of the coordinator or weaken tests to fit extraction. UI integration still verifies the actual wiring. Transport tests compare exact wire body, method, path, cursor, typed errors and 404 cleanup; import-boundary checks should prevent domain-to-presentation dependencies where practical. Run Go build/vet/test/full race, make lint/web-build, Vitest, all four Playwright suites and actual binary startup at the final merged T16 head. Record actual commit, commands and outcomes; no new CI dependency. Real-provider acceptance belongs to T14. If a behavior change is genuinely necessary, stop and review the change separately.

Acceptance is simpler ownership and independent testability, not an arbitrary line-count goal. T15 is free to change appearance and UI composition, not the established domain contracts.
