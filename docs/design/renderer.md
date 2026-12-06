# Renderer design

Status: **D3 accepted design baseline (PR #1)**. Implements the presentation contract for FR-02, FR-03, FR-04, FR-05 and AC-02/03/07 in [requirements](../requirements.md). Read the [domain model](../domain-model.md) first. This document specifies intended behavior, not implemented features.

## 1. Responsibility and data flow

![Renderer architecture](../assets/diagrams/renderer.svg)

The backend interprets the pinned WorkDefinition and authoritative GameState to derive a PageView. The browser renders that view and dispatches interaction intents. It does not evaluate gameplay conditions, mutate game variables, execute effects or interpret authored code. PageView is a transient projection, not a domain entity, persisted copy, or independent service.

The renderer is shared by the editor preview and player. A layout registry selects a page layout; a component registry selects the renderer for an element kind. Chat content is supplied by the session/application controller separately from authored elements. The renderer consumes resolved display data and callbacks, not repositories, model providers or play-session mutation APIs directly.

## 2. Layout and component contracts

Each page has one layout and an ordered list of elements. Layout-specific fields and allowed component properties are strictly decoded and validated.

| Layout | Required configuration | Regions |
| --- | --- | --- |
| chat | characterId | Header, conversation feed, flow elements, composer |
| scene | backgroundAssetId, finite positive aspectRatio (width / height) | Header, scene canvas, flow action area |

The chat header and conversation use display-safe character data, authored opening content and actual conversation history/action feedback. The composer is a platform control, not an authored action. Chat layout does not allow positioned elements. Scene canvas contains the background and positioned elements; its flow area contains ordinary buttons. The scene aspect ratio must match the approved background asset's intrinsic ratio within a documented validation tolerance; do not crop or stretch the art independently of its overlay.

All authored elements have id, kind and optional visibleWhen. The following table defines kind-specific fields; rect is a placement field, not an arbitrary style object.

| Kind | Required properties | Optional properties | Chat | Scene |
| --- | --- | --- | --- | --- |
| button | label, actionId | rect | Flow only; rect prohibited | Flow if no rect; canvas if rect present |
| hotspot | label, actionId, rect | None | Unsupported | Canvas only |
| image | assetId | alt, rect | Flow only; rect prohibited | Canvas; rect required |
| text | text | rect | Flow only; rect prohibited | Canvas; rect required |

The optional visibleWhen applies to every kind. Text and image never accept actionId. A nonempty accessible label is required for buttons and hotspots. Decorative images use empty alt; authored meaningful images should have descriptive alt. Unknown fields, missing required fields, incompatible placements, invalid references and unsupported kinds are rejected. No arbitrary CSS, raw HTML, JS or nested layout DSL. Visual tokens and responsive layout are platform-owned in this release.

## 3. Component capability and registration

Use static React layout and component registries keyed by known kinds. The top-level renderer selects an implementation rather than adding story-specific branches. Components receive typed display props and an activation callback with the element ID. Unsupported view/schema kinds surface a controlled error; never silently substitute another kind.

The Go work domain owns the authoritative capability descriptions and validation rules. The descriptors specify kind, description, supported layouts, field requirements, constraints and interaction contract, including common element fields. For example, hotspot requires a label, normalized rectangle and reference to an existing action and supports only scene layout. The frontend implements the corresponding discriminated TypeScript types and mappings. Contract tests exercise the same accepted fixtures and verify that all declared kinds have implementations and that unsupported combinations are rejected. Do not introduce cross-language code generation or dynamic plugin loading merely for four kinds.

The creator agent receives layout, component and effect specifications as structured capability data. Current work resources and available asset metadata are supplied as scoped context or read-only tool results. Only domain editing tools (e.g. propose_changes) are registered with Axiom. A UI component is not an Axiom tool. D6 determines the final context/tool boundary. New component kinds require an implementation, descriptor, validation and tests; a new authored page using existing kinds requires data only.

## 4. Scene geometry and responsive presentation

Use a relatively positioned HTML scene container sized to the displayed background image with an invariant aspect ratio. Render the background as an image, and place positioned elements absolutely within the same content rectangle. Coordinates are normalized relative to this rectangle, not the viewport or any surrounding letterbox.

A rect has finite x, y, width and height; x/y are nonnegative, width/height positive, and x + width and y + height do not exceed 1. Map coordinates to percentages. Preserve aspect ratio at all viewport widths; no independent object-fit cover cropping or transforms that misalign the overlay. Canvas elements stack in authored array order (later on top); background stays below them. Flow elements preserve their relative authored order. Display-only overlays do not intercept pointer input. Use native accessible buttons for interactive targets, keyboard focus and visible focus/disabled treatment. Ensure the reference works have usable touch targets at phone width; when either displayed edge of a visible positioned control is below 44 CSS pixels, expand only the deficient axes of its transient hit area without changing its authored visual rectangle. Center the expansion where possible and shift it inward at the scene edge. If the scene is unmeasurable or too small, or if expansion would overlap another interactive area, use a non-interactive marker and one accessible flow-area button for that same element. Protect all visible authored targets (including disabled controls); conflicting expansion candidates fall back without changing the authored stacking order. In either presentation use the original elementId, label and enabled state, with no second action binding. Apply the same missing-background safety and preview selection rules. Overlapping interaction regions follow the defined stacking order. Test both pointer and keyboard activation.

Use standard React, CSS and image/SVG rendering; no game-engine canvas, physics or scene-object hierarchy is needed.

## 5. Assets and location hints

The proposed [D11](asset-library.md) extends approved catalog sources with bounded raster upload and trusted compilation of structured vector drawings. The original bundled-only rules below remain for the initial baseline and bundled assets; after #68, dynamic assets use the same immutable reference/geometry/rendering rules. No raw model/user SVG or new layout type.

Use a bounded catalog of approved local assets with stable immutable resource references. A work's local asset IDs reference immutable catalog IDs; only the server catalog resolver reads paths. The server resolves them into controlled display references; never expose arbitrary filesystem paths or fetch model-provided URLs. Use only maintainer-approved trusted bundled/catalog SVG bytes, with immutable content identity, safe path resolution, appropriate serving headers and image-only rendering, not injected executable markup. Arbitrary user/model SVG uploads are outside scope; no general-purpose sanitizer subsystem. Replacing bytes requires a new reference; old revisions must resolve the original content. [D7 persistence and API](persistence-api.md) defines the manifest, content identity and controlled asset serving.

The catalog may describe an asset's subject, intrinsic dimensions and named normalized anchor rectangles (e.g. table in a living room). These are optional authoring hints for the model or editor, not gameplay objects. For the acceptance fixture include a known room and table anchor so a text-only model can reliably propose a hotspot. Resolve the hint to an explicit rect in the authored element. Player rendering never resolves semantic anchor names. If an anchor is unavailable, use explicitly supplied coordinates or request creator clarification; do not claim visual understanding from text metadata alone.

No image generation, remote URL ingestion, general upload manager or vision dependency is required. Missing approved assets are a validation error. A load failure at runtime is reported with a controlled placeholder/error state; do not display misaligned actionable hotspots over a missing background.

## 6. State binding and PageView

Use the shared typed Condition evaluator on the server. Derive visibility from Element.visibleWhen; derive enabled for interactive kinds from visibility and the referenced Action.when. Missing conditions are true. The server always re-evaluates these checks during activation, even if a previously returned view indicated enabled. No frontend expression evaluator or optimistic gameplay mutation.

A PageView is a read projection of one page and one coherent state snapshot. A player view omits hidden elements entirely (including their content) and returns only display-safe data. The required actionId in the section 2 table belongs to authored WorkDefinition elements, not Player PageView. The projection intentionally omits actionId, even for visible interactive elements such as the disabled hotspot below. Visible interactive elements carry enabled; disabled targets must not dispatch actions. Activation uses the original pageId/elementId; the server resolves the binding from the pinned definition. The editor can inspect hidden resources through the authored resource model. A preview projection may include visibility metadata for selection overlays, but the actual page appearance follows the same visibility rules.

Illustrative player projection after parcel delivery (the hotspot is visible but disabled; exact HTTP envelope in D7):

```json
{
  "schemaVersion": 1,
  "revisionId": "rev_3",
  "stateSequence": 5,
  "page": {
    "id": "shop",
    "title": "Bookshop",
    "layout": {
      "kind": "scene",
      "backgroundAssetId": "shop_art",
      "aspectRatio": 1.5
    },
    "elements": [
      {"id": "counter", "kind": "hotspot", "label": "Leave parcel", "rect": {"x": 0.3, "y": 0.55, "width": 0.4, "height": 0.2}, "visible": true, "enabled": false},
      {
        "id": "parcel_image",
        "kind": "image",
        "assetId": "parcel_art",
        "rect": {"x": 0.43, "y": 0.58, "width": 0.12, "height": 0.1},
        "visible": true
      },
      {"id": "return", "kind": "button", "label": "Back", "visible": true, "enabled": true}
    ]
  }
}
```

The response additionally supplies resolved display-safe asset references for the IDs it exposes, and for chat the character name/avatar display data. Conversation feed data is obtained from the session/controller, not embedded as authored elements. Do not send persona instructions, worldbook content, condition definitions, effect arguments or the entire WorkDefinition to the player by default. The creator/debug interface is separate. The logical projection uses the same schemaVersion compatibility checks as the work model; incompatible versions fail clearly.

## 7. Interaction dispatch

The player controller supplies an activation callback; the renderer emits the selected element ID. The controller submits the play-session ID in its API scope and a request body such as:

```json
{
  "pageId": "shop",
  "elementId": "counter",
  "expectedStateSequence": 5,
  "requestId": "request_001"
}
```

The backend resolves the pinned revision and current page, validates the element and its visibility, resolves actionId itself, validates the action condition, and atomically executes its effects. Never trust client-supplied effects or action bindings. Return an authoritative result with updated PageView and action feedback. During a request, disable competing state-changing input; on failure show the error, and on stale/busy results reconcile by reading the current session view. Retries of an uncertain action use the same request ID and payload. Do not let delayed responses overwrite newer authoritative state. D4 specifies execution, sequence and idempotency semantics; [D7 persistence and API](persistence-api.md) specifies the HTTP envelope.

Dialogue sending is a separate player operation, not an authored action effect. It shares the session admission policy with actions.

## 8. Shared editor preview

The editor uses the same PageView projection and PageRenderer/layout/component implementations. Default preview is based on the selected definition and initial variable values, without creating or mutating a live play session. In edit preview, selection is an editor-owned interaction independent of gameplay enabled state: a visible disabled action element may still be selected through an editor selection overlay or resource explorer. Player mode never dispatches disabled actions. Chat input is disabled in preview. Editor selection and property overlays belong to the editor, not authored data. Actual play uses a separate pinned play session. [D5 work editor design](work-editor.md) specifies saved/manual/proposal preview sources, candidate validation and unsaved changes. Unsaved preview uses a transient candidate without revision creation or a live play session. No separate simulated action engine.

### 8.1 Platform visual style and appearance

Use a restrained, modern workbench style for the editor and player: neutral low-saturation surfaces, a single accent color, system sans-serif typography, consistent spacing, modest corner radii and lightweight borders. Favor clear hierarchy and content over decorative effects. The editor's desktop workspace follows D5's suggested resource navigation, editing/preview and assistant/review regions; adapt to narrow screens without hiding essential controls. The player emphasizes the conversation or scene rather than editing chrome. Exact palette values and component dimensions are implementation choices within this direction, not authored work data.

Support light and dark appearance across the application. T11 establishes one shared stylesheet with semantic CSS custom properties (background, surface, elevated surface, text, muted text, border, accent, focus, disabled, success, warning and error; shared spacing and radius tokens as needed). Components use these tokens rather than independent hard-coded theme colors. Use ordinary CSS and React; no dedicated theming dependency, duplicate component trees, theme registry or custom skin editor.

Maintain one browser-local appearance preference: system (default), light or dark. Resolve system from `prefers-color-scheme`, follow system changes while in system mode, and apply the resolved light/dark theme at the application root using a `data-theme` attribute and matching CSS `color-scheme`. Persist only the preference in `localStorage`; invalid/unavailable storage falls back to system mode without blocking the UI. Use one small shared controller; do not put theme state inside individual renderer components. T12 exposes an accessible appearance control in the editor toolbar; T13 reuses the same control and preference in the player header or menu. A compact sun/moon affordance with a labeled System/Light/Dark choice is sufficient. Switching must not reset edit buffers, navigation, play sessions, dialogue or pending requests.

Theme is a presentation preference only. Never persist it in WorkDefinition, revision/proposal data, PageView, gameplay state or backend configuration. Do not expose it to model tools. Preserve authored artwork, avatars, image colors, scene aspect ratio, normalized geometry, stacking order and action semantics; do not darken artwork with a global filter. Preview and player use the same renderer and appearance tokens. Provide legible text, visible keyboard focus and distinguishable enabled/disabled/error states in both themes, including forms, conversation, proposal diffs and debug information. Use text/icons in addition to color for semantic status; preserve contrast for authored text overlays independently of the surrounding theme. Verify at desktop and phone widths. Theme switching is not a new gameplay operation.

## 9. Implementation organization

Keep a small modular frontend: web/src/renderer/{PageRenderer.tsx, ElementRenderer.tsx, registry.ts, types.ts, layouts/, components/}, with editor and player controllers outside the renderer and API handling outside presentational components. The Go work package owns capability descriptions, conditions and validation; player owns PageView projection from authoritative snapshots; HTTP API exposes the view; agent consumes capability descriptions. Names are illustrative; do not create empty abstractions.

## 10. Verification

| ID | Acceptance check |
| --- | --- |
| R-01 | Both supported layouts resolve dynamically from data. |
| R-02 | All four component kinds render from typed views. |
| R-03 | Reject invalid kinds, fields, references and layout/placement combinations. |
| R-04 | Geometry remains aligned across phone and desktop widths; keyboard and touch activation work. |
| R-05 | Replacing a button with a hotspot reuses the same action identity and behavior. |
| R-06 | State changes update visibility and enabled state from the server projection. |
| R-07 | Direct activation of a hidden/disabled or wrong-page element is rejected by the runtime. |
| R-08 | Same definition and state produce equivalent preview/player presentation; preview does not mutate play. |
| R-09 | Missing/broken assets fail clearly and cannot expose misleading hotspots. Historical revisions retain original assets. |
| R-10 | Independent fixture renders without changes to platform code. |
| R-11 | Backend descriptors, validator and frontend types/registry agree on supported kinds and contracts. |
| R-12 | Light and dark appearance share semantic tokens and renderer; system default and persisted preference work; both themes preserve artwork/geometry and readable, accessible interactions at desktop and phone widths. Theme changes do not alter authored content, edit buffers or live session state. |

Unit-test projection and domain validation without a model; test React rendering and responsive geometry with fixtures; exercise actual action integration in browser tests. No runtime claim until implementation and tests exist.
