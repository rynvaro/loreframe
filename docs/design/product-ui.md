# D9 — Product UI/UX refinement and localization (T15)

Status: proposed after maintainer inspection of the T13 product. [T16 / #47](https://github.com/rynvaro/loreframe/issues/47) and its four behavior-preserving refactoring children must merge and pass regression first (see [D10](frontend-architecture.md)). [T15 / #45](https://github.com/rynvaro/loreframe/issues/45) then precedes [T14 / #23](https://github.com/rynvaro/loreframe/issues/23). T01–T13 are merged; the maintainer reported combined-main regression passed at `b177a06`. This is an additive presentation/navigation refinement, not a replacement of D1–D8.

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

- Use a shared design system: indigo accent, neutral surfaces, consistent spacing and icons, semantic controls and focus, light/dark/system, responsive panels. Collapse developer diagnostics; explain errors at the relevant field and retain details on demand. Empty/loading/error states must be intentional, not placeholder projects. Do not invent metadata, story content, asset generation or uploads.
- Localize platform chrome in en-US and zh-CN, system/browser default and persisted override; English fallback. Use a maintained i18n library or equivalent simple implementation. Keep authored story content, assistant output, IDs and frozen request payloads unchanged. Localize accessible names and typed error/status presentation. Locale switches preserve draft, proposal, pending operation, active controller and session identity.
- Keep PlayerController, feed, renderer and API as authority boundaries. Consume the reviewed T16 controller boundaries; adapt presentation, not another domain rewrite. Share navigation, locale and design primitives where actually needed. Preserve exact same-ID replay, admission fencing, coherent authoritative reads and pinned revisions. Safe Markdown rendering must disallow raw HTML and unsafe URL schemes. Proposal suggestions remain reviewable actual server proposals, not text-driven approval.
- Studio provides clear save/discard, current saved play, historical play, contextual preview and proposal review. Play is independent of Studio, with gallery/back/restart controls, chat/scene experiences and opt-in local debug. No new game mechanics or content translation.

## Ordered implementation

T15 is a tracking gate. After T16 acceptance, implement [T15.1 / #52](https://github.com/rynvaro/loreframe/issues/52) (application shell/routes/gallery/localization foundation), [T15.2 / #53](https://github.com/rynvaro/loreframe/issues/53) (Studio presentation and safe Markdown), then [T15.3 / #54](https://github.com/rynvaro/loreframe/issues/54) (immersive player, localization completion, integrated visual acceptance). Each child merges and passes regression before the next; no domain refactor or backend contract expansion in this phase.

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
