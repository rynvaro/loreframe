# D9 — Product UI/UX refinement and localization (T15)

Status: proposed after maintainer inspection of the T13 product. [T15 / #45](https://github.com/rynvaro/loreframe/issues/45) precedes [T14 / #23](https://github.com/rynvaro/loreframe/issues/23). T01–T13 are merged; the maintainer reported combined-main regression passed at `b177a06`. This is an additive presentation/navigation refinement, not a replacement of D1–D8.

## Product entry points

One React application served by the existing same-origin Go service. The default route `/` is Play, a gallery of actual saved works. `/studio` is the creator library/editor entry; `/play/:workId` starts a saved-head play session after deliberate user navigation. Studio can also play a selected historical revision. Back/reload/direct-route handling must respect explicit dirty-state/uncertain-operation and session cleanup rules; never silently recreate an expired or unknown session. Use existing APIs; no publication schema, authentication, or public Internet security claim. All works are local saved works, not a separate marketplace. Route transitions must be testable in the production binary.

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
- Keep PlayerController, feed, renderer and API as authority boundaries. Adapt Workbench presentation, not a broad domain rewrite. Share navigation, locale and design primitives where actually needed. Preserve exact same-ID replay, admission fencing, coherent authoritative reads and pinned revisions. Safe Markdown rendering must disallow raw HTML and unsafe URL schemes. Proposal suggestions remain reviewable actual server proposals, not text-driven approval.
- Studio provides clear save/discard, current saved play, historical play, contextual preview and proposal review. Play is independent of Studio, with gallery/back/restart controls, chat/scene experiences and opt-in local debug. No new game mechanics or content translation.

## Verification and delivery

Use #45 acceptance criteria: actual empty/populated screens, both locales/themes, keyboard/touch, desktop/mobile, navigation/deep-link reload, safe Markdown, no loss of dirty/uncertain state and full regression. Maintainer visual and usability acceptance is required. T14 retains original AC-01–07, R-12 and AI-14, actual configured provider and delivery evidence. Deliver one runnable product; record two complementary demo flows (Creator Studio and Player Experience) using the same saved reference work. Mockups do not count as evidence. No credentials or private assessment materials.
