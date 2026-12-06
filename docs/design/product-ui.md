# D9 — Product UI/UX refinement and localization (T15)

Status: original D9 reviewed and merged in PR #46; T15.1–T15.3 merged; follow-up proposed after hands-on inspection. See the follow-up below for current scope. [T16 / #47](https://github.com/rynvaro/loreframe/issues/47) and its four behavior-preserving refactoring children must merge and pass regression first (see [D10](frontend-architecture.md)). [T15 / #45](https://github.com/rynvaro/loreframe/issues/45) then precedes [T14 / #23](https://github.com/rynvaro/loreframe/issues/23). T01–T13 are merged; the maintainer reported combined-main regression passed at `b177a06`. This is an additive presentation/navigation refinement, not a replacement of D1–D8.

## Product entry points

One React application served by the existing same-origin Go service. The default route `/` is Play, a gallery of actual saved works. `/studio` is the creator library/editor entry; `/play/:workId` shows the saved-work entry and starts a saved-head session only after an explicit Start/Restart action. Studio can also play a selected historical revision. Controlled navigation respects dirty-state/uncertain-operation and session cleanup rules; direct entry/reload never silently creates or recreates a session. Use existing APIs; no publication schema, authentication, or public Internet security claim. All works are local saved works, not a separate marketplace. Route transitions must be testable in the production binary.

### Production routing and direct entry

The existing Go static-serving boundary must support GET/HEAD of recognized UI routes (`/`, `/studio`, and `/play/:workId` with one valid work-ID path segment) by serving the built application shell. At the T13 baseline, `serveStatic` only maps the root to `index.html`. T15.1 may adjust this presentation-serving boundary, not business handlers, endpoint contracts or storage. Preserve existing Host/Origin checks, method restrictions, bounded regular-file reads and path containment. Existing API and health routes retain precedence. Do not implement an unrestricted catch-all HTML fallback: unmatched API routes, missing static assets, malformed/unrecognized UI paths and disabled-UI behavior retain their existing error semantics. A syntactically valid play URL for a nonexistent work displays the actual work lookup error; it must not create a session.

Opening a Play URL directly or hard-reloading it is a read-only entry: load the saved work, show Start (or an explicit Restart action where appropriate), and issue no session-creation POST on mount, route restoration or preference change. Resolve and pin the actual saved revision when the user explicitly starts; retain the exact existing creation/retry identity for the attempt. Gallery navigation opens this entry; Studio may retain its explicit saved/historical revision play action. No automatic recreation of an expired, lost or uncertain session.

### Departure and browser lifetime

For application-controlled navigation, including browser back/forward within the application, consult the existing dirty/invalid draft and uncertain-operation guards before committing departure. Canceling departure preserves the original route/history position, editor buffer, pending request, controller and active session; do not close the session or dispatch a new one merely because a navigation was attempted. An accepted departure delegates cleanup to the existing lifecycle owner, retaining known/late IDs and retryable cleanup failures under the reviewed D10 contracts. Do not duplicate domain admission or recovery rules in the router.

Hard reload, tab close, browser termination and external navigation are different from controlled in-app departure: use browser-supported best-effort warnings when unsaved or uncertain work is at risk and best-effort existing session cleanup where possible. Browsers can suppress warnings, terminate a document without lifecycle events, or interrupt asynchronous cleanup. Do not promise preservation of in-memory drafts, replay identity across document destruction, or successful cleanup on forced exit. Saved revisions remain durable; existing server lifecycle limits and explicit recovery behavior still apply. No new persistence or unload-time mutation mechanism is required.

### T15.1 route acceptance

- Against the built Go binary, verify direct GET/HEAD and hard reload of all supported UI routes, actual entry rendering and same-origin API calls. Verify unknown API route and missing asset return their existing non-HTML error responses, and unrecognized/malformed UI paths do not fall back to the shell. Preserve existing static/Host/Origin/method checks.
- Instrument actual session-creation requests: direct entry and hard reload of a valid Play URL issue zero creation POSTs; explicit Start issues one logical creation with the existing retry semantics. Unknown work, back/forward restoration and theme/locale changes must not implicitly start play. Existing pending/unknown entry recovery remains covered.
- Exercise controlled navigation and browser back/forward with dirty/invalid drafts, pending/unknown operations and active sessions. Cancel a guarded departure and verify the original route, state and controller/session remain intact with no unintended create/close; accept departure and verify existing cleanup/recovery ownership. Document browser unload limitations separately from deterministic in-app guarantees.

## Visual concepts (English)

These editable SVG wireframes are high-fidelity layout references recreated from the conversation's proposed SVG designs, with a separate player gallery added. Illustrations and example data are hypothetical; they are not actual product screenshots, nor new story-specific assets. Use real existing approved assets or neutral placeholders in implementation. The SVG hotspots/selection frame illustrate existing selection and geometry controls, not a requirement for drag-and-drop resizing.

### Creator Studio library

![Studio library](../assets/studio-library.svg)

### Creator Studio editor

![Studio editor](../assets/studio-editor.svg)

### Player gallery (default entry)

![Player gallery](../assets/player-gallery.svg)

### Player experience

![Player experience](../assets/player-experience.svg)

## Implementation constraints

- Use a shared design system: indigo accent, neutral surfaces, consistent spacing and icons, semantic controls and focus, light/dark/system, responsive panels. Collapse developer diagnostics; explain errors at the relevant field and retain details on demand. Empty/loading/error states must be intentional, not placeholder projects. Do not invent metadata or story content, and expose asset generation/uploads only when the actual D11 capability is available.
- Localize platform chrome in en-US and zh-CN, system/browser default and persisted override; English fallback. Use a maintained i18n library or equivalent simple implementation. Keep authored story content, assistant output, IDs and frozen request payloads unchanged. Localize accessible names and typed error/status presentation. Locale switches preserve draft, proposal, pending operation, active controller and session identity.
- Keep PlayerController, feed, renderer and API as authority boundaries. Consume the reviewed T16 controller boundaries; adapt presentation, not another domain rewrite. Share navigation, locale and design primitives where actually needed. Preserve exact same-ID replay, admission fencing, coherent authoritative reads and pinned revisions. Safe Markdown rendering must disallow raw HTML and unsafe URL schemes. Proposal suggestions remain reviewable actual server proposals, not text-driven approval.
- Studio provides clear save/discard, current saved play, historical play, contextual preview and proposal review. Play is independent of Studio, with gallery/back/restart controls, chat/scene experiences and opt-in local debug. No new game mechanics or content translation.

## Ordered implementation

T15 is a tracking gate. After T16 acceptance, implement [T15.1 / #52](https://github.com/rynvaro/loreframe/issues/52) (application shell/routes/gallery/localization foundation), [T15.2 / #53](https://github.com/rynvaro/loreframe/issues/53) (Studio presentation and safe Markdown), then [T15.3 / #54](https://github.com/rynvaro/loreframe/issues/54) (immersive player, localization completion, integrated visual acceptance). The first three children are merged. The ordered follow-up below extends T15 before acceptance; preserve original contracts except any explicitly reviewed, evidence-backed creator diagnostic/fix.

## Visual-system follow-up (proposed)

See [Loreframe visual system](visual-system.md) and its English component specimen. #63 introduces Radix Primitives, Lucide and a refined shared CSS token/component system without a Tailwind migration; #64 applies the same primitives to image-first asset discovery and guided editing; #65 verifies actual visual quality across gallery, Studio and player at desktop/phone widths, both themes/locales. Preserve all controllers and guards. This refines D9/D11 presentation only and changes no dependency edges.

## Verification and delivery

Use #45 acceptance criteria: actual empty/populated screens, both locales/themes, keyboard/touch, desktop/mobile, navigation/deep-link reload, safe Markdown, no loss of dirty/uncertain state on controlled navigation, explicit browser unload limitations and full regression. Maintainer visual and usability acceptance is required. T14 retains original AC-01–07, R-12 and AI-14, actual configured provider and delivery evidence. Deliver one runnable product; record two complementary demo flows (Creator Studio and Player Experience) using the same saved reference work. Mockups do not count as evidence. No credentials or private assessment materials.

### T15.1 document-exit limits

The application can guard its indexed, same-document history entries. It cannot
persist unsaved drafts, frozen request identities, or in-flight work across forced
document destruction. For dirty or uncertain work and active sessions, the app
requests the browser's standard unload warning; the browser controls whether it
shows one. On non-cached `pagehide`, the existing creator/play lifecycle owner
attempts its usual cleanup, but a browser can end the request at any point. There
is no guarantee of a DELETE, a retry handle surviving document destruction, or
recovery of an unreturned session ID. Server expiry remains the fallback. A
fresh or restored document on `/play/:workId` loads saved work without creating a
session; only an explicit Start or Restart can create one.

## D9 follow-up — task-oriented authoring after hands-on inspection

Status: proposed follow-up; implementation requires review. At main `b8549ca`, T16 and T15.1–T15.3 are merged, but #45 remains open. Maintainer inspection found (1) selecting Entry page leaves the editor below unrelated preview sections; (2) adding an image requires manually creating an asset reference first; (3) choosing a background with ratio 1.2 leaves the default 1.5 ratio and save is rejected; (4) creator add-character instruction exhausts its 16-step budget while actual character dialogue returns model replies; (5) closing play and starting again loses the previous dialogue, as designed in D7. These are reported observations, not a diagnosis of the creator failure. Passing fake-provider tests does not establish usability or real tool compatibility.

### Product task journey

The primary product is an AI-assisted editor, not a general game-engine inspector. Keep the existing gallery, independent Studio and player routes. The core journey is create chat-first work → converse → ask AI to add a scene with entry, action and return → inspect exact proposal and candidate → approve → play within one session → ask AI to change the interaction entry to a hotspot retaining the action → repeat at phone width → ask AI to add conditional worldbook knowledge → inspect actual match/miss context → recover from an invalid/stale modification → reopen and edit the saved work and play earlier revisions. All modifications are to the same work. The final reference work and recording remain T14. T15.7 is a usability rehearsal, not a substitute for T14 evidence.

### Workspace and modes

Before entering the workspace, offer AI-assisted or manual initialization with durable editable drafts, resume from the library, and explicit conversion into a playable story. See [story initialization](story-initialization.md) and its separate English SVG. #75 implements the backend before #63; the following two workspace concepts remain unchanged.

![AI-first authoring concept](../assets/studio-ai-first.svg)

![Contextual page editor concept](../assets/studio-context-editor.svg)

These English SVG concepts supersede the earlier Studio editor composition, not the player/library concepts or domain contracts. Example text and art are schematic; they do not demonstrate real provider success or imply image generation/upload. Use responsive React/CSS and existing renderer.

- Open a work in **AI Create**. Left navigation exposes story settings (title, opening, entry page), characters, pages/scenes, worldbook and advanced resources. Top bar exposes work identity, dirty/save state, save/discard as applicable, saved play, versions, and return. Center is the conversation, real proposal summary, validation and approve/reject/detail actions; right is contextual read-only preview. A proposal with affected pages can default to a deterministic affected page (prefer current target if present, then first affected valid page). Non-page edits show their actual diff without pretending there is a scene preview. Approving a validated proposal is an explicit server operation; preview never applies it.
- Selecting a resource switches to **Edit** with its actual editor visible immediately, not another scrolling section. For pages/elements, show canvas, selected page content, selection-linked inspector and quick-create controls. For title/opening/entry/character/worldbook, show relevant fields without unrelated preview. Entry page selection uses meaningful page names/types. Versions and advanced resources have their own focused surfaces; no loss of capabilities. At narrow widths use explicit tabs or stacked focused panels with accessible navigation, not a hidden editor far below unrelated content.
- View choice is presentation state, not work/session identity. Keep one existing coordinator and creator conversation owner per work generation; retain the same play-entry ownership and approval identity. Do not unmount the conversation owner when switching view. Preserve invalid local field text/form validity and dirty buffer through mode changes; retain the form identity where necessary or require the existing explicit discard/repair path, never silently reset. Preserve exact request/recovery, session cleanup and dirty-navigation guards, including browser traversal. Appearance/language changes retain identity. Use existing shared locale/theme with en-US and zh-CN.
- Primary navigation uses meaningful names instead of generated IDs. Advanced references, literal formats, geometry and raw diagnostics remain available on demand. No new global state framework.

### Guided operations and preview

Use the existing typed operations and validation path. A guided create dialog collects a complete intent and commits one guarded draft batch (not a save). Compose against current working definition; reject if generation/target/admission changed or form invalid; cancellation leaves draft untouched. A batch must not partially enter the buffer, duplicate an existing reference unnecessarily or introduce a second mutable head. Preserve typed raw numeric literals and server-authoritative validation.

| Intent | Guided input | Existing data operations |
| --- | --- | --- |
| Add chat page | Name, character | Valid chat page; no missing character |
| Add scene / change background | Choose actual approved image | Reuse or create work asset reference, derive aspect ratio from catalog, upsert page/layout |
| Add image | Choose catalog thumbnail, optional alt text and position | Reuse/create work asset, upsert image element |
| Add text | Content and optional supported scene position | Upsert text element |
| Add interaction | Label, button/hotspot, navigate/notify/typed state effect or existing action | Create action and element together or bind existing action; preserve action identity when changing entry |
| Edit worldbook | Content, keywords, optional state predicates | Existing typed worldbook operation |

No new gameplay effects; bounded upload and generation extend the existing catalog under [D11](asset-library.md) and #68. Catalog selection shows actual approved art, dimensions and human-readable descriptions, not arbitrary URLs or paths. Use existing local catalog and stable asset IDs/digests; prepare reference art as data during T15.4, never overwrite bytes used by old revisions. Derive scene ratio from approved metadata on selection (both 1.5 and 1.2 are valid when matched); backend geometry validation stays mandatory. Existing anchors or supported numeric positioning suffice; no full drag/drop engine required. Keep shared actions explicit: modifying a shared effect is a distinct operation from changing one element's interaction entry.

Manual preview follows selected page/element and the current valid draft, or current saved head when clean. Preserve explicit proposal and historical source views as read-only, pinned selections. Never silently show a saved snapshot as if an invalid draft were valid. Indicate source and validation/loading status; handle stale asynchronous replies using existing request/scope fences, debounce when useful. If a selected page disappears, explain and select a deterministic valid fallback. Map validation paths to the relevant field/resource with actionable local guidance and retained raw detail. Never discard invalid input or bypass the head guard just to render a preview. Actual play remains an explicit saved-revision operation, not candidate play.

### Creator reliability before cosmetic work

T15.4 investigates the actual exhausted-budget Run. Inspect Axiom's existing Run snapshots/events and terminal reason first, with bounded, opt-in, local, credential-safe tool/validation diagnostics correlated to Run and step IDs. Capture tool names, safe outcome categories, counts, limits and final candidate status; do not capture secrets, unrestricted provider payloads or hidden reasoning. Distinguish repeated reads, tool schema/argument failures, candidate rejection, adapter behavior and missing termination. Do not blindly increase MaxSteps. If the root cause is a kernel defect, review a focused upstream Axiom fix and pin the verified version; otherwise fix Loreframe's prompt/tool/adapter boundary. Keep existing terminal reconciliation and exact staged-candidate/approval semantics. Real configured provider must demonstrate add character, scene+interaction, same-action hotspot, conditional lore and failure recovery; unavailable access remains an explicit blocker. UI pending/result/error status must be factual. Live granular progress is optional unless actual event support is established; never invent it.

### Assessment interpretation and early scene proof

The assessment permits independently authored or AI-assisted artwork; it explicitly asks for AI-driven addition of an interactive page, subsequent localized modification of an existing interaction, and data-driven rendering. It does not mandate an in-editor image generator, a vector database, or arbitrary generated UI code. Distinguish visual asset creation from page composition and interaction authoring. The current implementation can reference approved image bytes and compose pages/elements/actions from data; its actual live creator effectiveness and the quality of the composed scene have not yet been established. A failed creator Run is not evidence that the renderer cannot express a living room. Do not infer that a visually convincing mockup is a running feature.

**Move the first real scene proof to T15.4, before the workspace redesign.** Prepare a minimal coherent set of original approved artwork as catalog data (living-room background, supper object, optionally an avatar), with immutable IDs/digests, accurate intrinsic geometry and verified table anchor. Artwork may be drawn as trusted SVG or produced externally and imported by the maintainer into the existing catalog; no runtime image-generation tool or dynamic registration prerequisite for this first proof; #68 implements those library capabilities next. This is a material change to the task order: do not wait until T15.7 to prepare usable scene art. The rehearsal work starts chat-only; the catalog may contain artwork but must not contain a prebuilt living-room page, action, entry or precomputed proposal for this work.

Use the actual editor and configured provider to request addition of a living room and an entrance from chat, with leave-supper action and return. Inspect the exact proposed changes, render the actual candidate, approve and play chat → scene → action → original chat with continued real dialogue and state-aware feedback. Then issue a separate local instruction to move the existing action from its button to the table hotspot. Verify the actual candidate/diff, unchanged action identity/effects, persisted revision and repeat play at phone width. Use a natural-language request without internal IDs; include a distractor resource and the unrelated existing bookshop/parcel art to demonstrate grounded selection, not a hardcoded living-room workflow. Record actual screenshots, Run/proposal/revision evidence and remaining limitations. If art is absent in #62, the creator should explain the missing prerequisite or ask for suitable material, not invent an ID, silently substitute unrelated art, or loop until budget exhaustion. #68 adds explicit upload/generate options. If the current model or UI prevents the proof, record the specific blocker and apply bounded corrections in T15.4, not a speculative renderer redesign.

### Retrieval-grounded creator tools

The agent editing requirement is interpreted as tool-mediated discovery, reading and validated targeted modification of the current work. This is retrieval-augmented context in a broad sense, not a requirement for embedding-based RAG. Existing tools are the initial design:

| Tool | Retrieval or editing responsibility |
| --- | --- |
| list_resources | Enumerate scoped resource IDs/summaries; search by resource kind/page scope and optional substring filter, including approved catalog assets |
| read_resource | Read exact pinned-revision resource and catalog metadata, descriptions, intrinsic dimensions and anchors |
| propose_changes | Submit a complete typed batch against that same pinned base; server validates and stages the candidate |

Use selection as a hint, not as authority; current resource definitions and actual existing references determine the target. Prefer exact structured lookup and relationship traversal to similarity ranking for IDs, action bindings and dependencies. The model should read relevant resources and use authoritative tool results to construct the minimal modification, not re-create an entire work or hardcode names. Diagnose actual discovery and tool-schema failures, repeated reads, ungrounded IDs and rejected operations using the bounded diagnostics. Demonstrate the retrieval → read → proposal relationship from actual tool outcomes and candidate diff, including localization/ambiguity where relevant. A missing resource must be explicit; ask for clarification or perform a bounded broader lookup rather than guess. Improve existing filtering, metadata, scoped retrieval, prompt or schema only when actual evidence warrants it; no vector DB, embedding service, extra agent loop or generic search framework in this scope. If semantic retrieval becomes necessary at larger scale, propose it separately with measured failure examples. Worldbook activation at player time remains a separate conditional retrieval mechanism under D6, and requires actual match/miss context proof.

### Extensible asset knowledge and style selection

The maintainer confirmed that dynamic upload and generation belong in the creation experience, not just a possible future remedy. See [D11 asset knowledge library](asset-library.md). After #62's early live scene proof, #68 extends the catalog with durable bounded upload and trusted vector generation, actual style/category retrieval and a multi-turn choose-then-compose flow. The initial producer uses the existing text model and safe structured drawing primitives; external image API/vision and semantic vector search are not prerequisites. #63 surfaces real assistant choices, #64 provides library browsing/upload/generate controls and direct selection. Generate is a distinct explicit creator action with a confirmed brief, frozen stable operation ID, and host-side one-asset grant; ordinary chat, search and choice of existing assets cannot write new catalog entries. Show pending/committed/cancelled/uncertain outcomes from D11, retain the exact retry identity while uncertain, and resolve the stored outcome before retrying; never promise rollback after publication. After generation, use the asset in a separate normal creator turn. Preserve the existing work model, renderer, proposal and immutable asset identity. No arbitrary SVG/HTML/JS or general vector editor.

### Optional persistence boundary

See [T17 design scope](session-continuity.md) and #66. The accepted D7 process-local contract remains in force unless T17 is separately approved and implemented. Closing play ends the session and starting again creates a new one; same-session scene navigation preserves committed history/state. Reopening Studio does not restore the prior conversation. Do not advertise Continue or recovered context without implementation. T17 is not required by AC-01–07; decide after usability rehearsal. No duplicate canonical history or durable in-flight Run recovery is assumed.

### Follow-up ordering and evidence

- [T15.4 / #62](https://github.com/rynvaro/loreframe/issues/62): real-provider creator diagnosis, retrieval grounding and early rendered scene proof.
- [T15.4a / #68](https://github.com/rynvaro/loreframe/issues/68): extensible asset knowledge library, upload, generation and grounded selection.
- [T15.4b / #75](https://github.com/rynvaro/loreframe/issues/75): durable story drafts and isolated AI initialization backend.
- [T15.5 / #63](https://github.com/rynvaro/loreframe/issues/63): AI-first/contextual workspace, lifecycle-preserving composition.
- [T15.6 / #64](https://github.com/rynvaro/loreframe/issues/64): guided operations, selection/draft preview and actionable validation.
- [T15.7 / #65](https://github.com/rynvaro/loreframe/issues/65): hands-on task rehearsal, integrated regression and maintainer usability acceptance.

All depend on this reviewed design and previous child acceptance. T15.4 includes the first actual scene proof. T15.4a follows with the explicitly scoped D11 extension, then Studio redesign. No additional unreviewed visual extension. No general domain rewrite. Keep T15 #45 open through real usability acceptance, then T14 #23. Use actual browser screenshots at desktop/phone width in both locales/themes, preserve existing behavior assertions and exercise pending/unknown/invalid state through modes/navigation. A maintainer must be able to create a page/image/action and approve an AI change without learning reference IDs or navigating unrelated sections. Record actual obstacles and bounded fixes. For serial development run full applicable verification on the exact final reviewed PR head, verify main base and merged tree equality, and reuse evidence only if build inputs and tree are identical. Rerun when tree/build inputs or commit-sensitive artifacts differ, and at T15/T14 acceptance gates. Source review is not test execution. No live-provider proof from fake fixtures.
