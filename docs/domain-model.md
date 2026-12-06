# Domain model

Status: **D2 accepted design baseline (PR #1)**. This document defines the domain contract for the accepted [product requirements](requirements.md). It is not a claim of implemented behavior. Renderer, runtime, editor, AI and persistence designs refine these semantics; exact Go structs and JSON Schema remain implementation work.

## 1. Identities and ownership

Separate four lifecycles: authored definitions, work/revision/proposal management, per-play runtime state, and dialogue/context data. A player action cannot mutate authored content. An author edit cannot mutate a pinned play session. Axiom owns the canonical dialogue history, not the work or gameplay state.

| Entity | Key fields / relationships | Owner |
| --- | --- | --- |
| Work | id, headRevisionId, createdAt | Work repository |
| WorkRevision | workId, revisionId, parentRevisionId, definition, createdAt | Work repository, immutable |
| WorkDefinition | schemaVersion, title, characters, opening, entryPageId, pages, actions, variables, worldbook, assets | Versioned authored data |
| Character | id, name, persona, optional avatarAssetId | Work definition |
| Opening | characterId, text | Work definition |
| Page | id, title, layout, elements | Work definition |
| Layout | kind, layout-specific configuration | Page |
| Component specification | supported kind, allowed properties and interaction contract | Platform capability, not authored instance |
| Element | id, kind, layout props, optional actionId and visibleWhen | Page |
| Action | id, optional when, ordered typed effects | Work definition |
| Effect | kind and typed arguments | Action |
| Variable definition | id, type, default | Work definition |
| Condition | conjunction of typed equality predicates | Embedded in Action, Element or WorldbookEntry |
| Asset | id, kind, stable resource reference | Work definition |
| WorldbookEntry | id, enabled, keywords, optional state conditions, content | Work definition |
| ChangeProposal | id, workId, baseRevisionId, candidate, operations, diff, validation, status, appliedRevisionId | Change manager |
| PlaySession | id, workId, revisionId, currentPageId, variables, stateSequence, dialogueSessionId | Game runtime (process-local) |
| GameState | currentPageId, actual variable values, stateSequence (logical view of PlaySession) | Game runtime (process-local) |
| ActionEvent | playSessionId, sequence, actionId, elementId, state changes, visible text, requestId | Game runtime |
| Dialogue history | Axiom SessionID, canonical committed messages | Axiom store (process-local) |
| ContextTrace | RunRef, invocation, revisionId, stateSequence, matched IDs, sanitized messages, attempt status | Loreframe debug trace |

Stable, work-local IDs for characters, pages, actions, variables, worldbook entries and assets; page-local IDs for elements. Never use array indices as identity. In the JSON work format, map keys are the resource IDs; mapped values do not duplicate the ID. Elements use an explicit id in the ordered array. All references use these IDs. Revision IDs are opaque. WorkDefinition is separate from runtime state and Axiom's Run/Session. No mutation of immutable snapshots.

A Work is identity plus a head pointer; its displayed title comes from the selected definition, not a second editable authority. Each successful save/application creates a new immutable WorkRevision containing a full definition. The parent is the preceding head (absent for the initial revision). schemaVersion identifies the data format, not the revision. Storage may index derived metadata, but it must remain consistent with the definition. A play session pins one exact revision, including stable asset content; later edits do not change it.

![Loreframe domain relationships](assets/diagrams/domain-model.svg)

## 2. Initial work format

Illustrative independent sample (not a fixed story engine). The same model must support multiple works and distinct page layouts. JSON field names are proposed; examples are partial except where noted.

```json
{
  "schemaVersion": 1,
  "title": "The Quiet Bookshop",
  "characters": {
    "keeper": {"name": "Avery", "persona": "A friendly bookshop keeper"}
  },
  "opening": {"characterId": "keeper", "text": "Could you leave the parcel on the counter?"},
  "entryPageId": "chat",
  "variables": {
    "parcelDelivered": {"type": "boolean", "default": false}
  },
  "pages": {
    "chat": {
      "title": "Messages",
      "layout": {"kind": "chat", "characterId": "keeper"},
      "elements": [
        {"id": "visit", "kind": "button", "label": "Visit the shop", "actionId": "go_shop"}
      ]
    },
    "shop": {
      "title": "Bookshop",
      "layout": {"kind": "scene", "backgroundAssetId": "shop_art", "aspectRatio": 1.5},
      "elements": [
        {"id": "counter", "kind": "hotspot", "label": "Leave parcel", "actionId": "deliver", "rect": {"x": 0.3, "y": 0.55, "width": 0.4, "height": 0.2}},
        {"id": "parcel_image", "kind": "image", "assetId": "parcel_art", "rect": {"x": 0.43, "y": 0.58, "width": 0.12, "height": 0.1}, "visibleWhen": {"all": [{"variable": "parcelDelivered", "equals": true}]}},
        {"id": "return", "kind": "button", "label": "Return to messages", "actionId": "go_chat"}
      ]
    }
  },
  "actions": {
    "go_shop": {"effects": [{"kind": "navigate", "pageId": "shop"}]},
    "go_chat": {"effects": [{"kind": "navigate", "pageId": "chat"}]},
    "deliver": {
      "when": {"all": [{"variable": "parcelDelivered", "equals": false}]},
      "effects": [
        {"kind": "set", "variable": "parcelDelivered", "value": true},
        {"kind": "notify", "text": "You left the parcel on the counter."}
      ]
    }
  },
  "worldbook": {
    "delivery": {
      "enabled": true,
      "keywords": ["parcel", "delivery"],
      "when": {"all": [{"variable": "parcelDelivered", "equals": true}]},
      "content": "The parcel contains a rare book for tonight's reading."
    }
  },
  "assets": {
    "shop_art": {"kind": "image", "catalogId": "bookshop_v1"},
    "parcel_art": {"kind": "image", "catalogId": "parcel_v1"}
  }
}
```

### 2.1 Characters, opening and entry

Character defines durable authored persona data; Opening is authored text attributed to a character, not a fabricated model reply. WorldbookEntry supplies conditional supplemental knowledge, not conversation memory or mutable gameplay facts. A work may define multiple characters, but the initial runtime has one active dialogue character per play session: all chat layouts and the opening must bind that character. Multi-character switching and autonomous NPC behavior are deferred. The entryPageId determines initial navigation; the reference acceptance work begins in chat. No standalone story graph, quest or inventory model is needed for the accepted scope.

### 2.2 Assets

Assets use work-local keys that reference approved immutable catalog IDs, not authored filesystem paths or executable HTML. The [D7 persistence design](design/persistence-api.md) specifies the resolver; the initial baseline uses trusted bundled/catalog SVG only. [D11](design/asset-library.md) extends it with approved bounded dynamic sources and System/Shared/Story discovery without adding an ownership field to WorkDefinition. New reference bindings are checked in authoring scope; pinned revisions resolve their existing immutable bytes. Promotion does not create a work binding or change an ID. No arbitrary user/model SVG uploads, inline executable markup or general-purpose sanitizer subsystem. Do not allow model-supplied scripts, raw HTML, JS expressions or remote fetch instructions. A revision's asset reference must continue resolving to the same content for the lifetime of that revision: use immutable bundled resources or immutable managed references; replacing an asset requires a new reference rather than overwriting old content. The catalog resolves stable bytes, intrinsic dimensions and optional authoring anchors; a PageView exposes controlled asset URLs. Optional catalog location hints (anchors) may help an editor locate objects. They are catalog metadata, not authored gameplay objects or a required WorkDefinition field.

### 2.3 Page, layout, element and component

A Page is an authored resource with one Layout and an ordered collection of Elements. A Layout describes the overall presentation; an Element is an authored instance of a platform Component kind. The component implementation and specification are platform capabilities, not user-authored executable code. The specification describes properties, constraints and supported interactions and is shared semantically by renderer, domain validator and creator agent. Component specifications are supplied to the model as capability data; the model uses domain editing tools, not renderer code. No Axiom-specific component registration or plugin loader is required.

Page layouts: chat (character binding, standard conversation feed and composer) and scene (responsive image/background and positioned elements). Text, image, button and hotspot are renderer primitives; chat layout supplies its standard feed/composer. Use normalized scene coordinates relative to the displayed scene image, preserving its aspect ratio; support accessible names, keyboard focus and mobile hit targets. [D3 renderer design](design/renderer.md) defines the layout slots, required properties and rendering rules. Chat forbids positioned elements; scene buttons may be positioned or flow-based, hotspots/images/text use normalized rectangles. Scene backgrounds require a positive aspectRatio consistent with the source artwork. Buttons/hotspots reference a declared actionId and resolve it via the server; moving the interaction from a button to a hotspot changes only the page element binding. Text and image are display-only in the initial contract. Asset rendering and state-dependent feedback must work without story-specific client branches.

### 2.4 Variable definitions, game state and shared conditions

Variable definitions declare the allowed type and default. GameState contains actual values initialized from the pinned revision's defaults, plus the current page and sequence; it is a logical view of PlaySession, not an additional authoritative store. Supported scalar types are boolean, integer, number and string. Integers must be representable exactly across JSON/Go/JavaScript (within the safe integer range); numbers must be finite. No implicit coercion, null, arbitrary nested objects or undeclared variables. Domain validation checks defaults, effect values and equality operands against the declared type.

An optional Element.visibleWhen uses the same Condition model as Action.when and WorldbookEntry.when. Missing conditions are true. When visibleWhen is false, the element is not rendered as an interactive target; the server also rejects action requests through that element. When an image becomes visible, the backend derives a transient PageView from the authoritative state rather than changing the work definition. Hidden elements are omitted from player views; enabled is derived for visible interactions. The frontend does not duplicate the condition evaluator. This is the initial state-binding mechanism; no separate Binding entity or expression language is needed. The action's own condition still governs whether a visible interaction can execute.

Conditions are deliberately small: conjunction of typed equality predicates over declared variables; no expression interpreter. If present, all must be a nonempty list; an absent condition is true. Equality is type-aware and does not coerce strings or booleans.

### 2.5 Worldbook matching

Worldbook matching: enabled entry AND (any case-insensitive literal keyword occurs in current raw input) AND all declared state predicates pass. Require nonempty keywords in v0.1. Match Unicode text consistently, sort by stable ID, and enforce documented bounds; reject oversized works rather than silently truncating matched entries. A later explicit always-on mode can be added if required. Match and injection are distinct trace fields.

### 2.6 Action and effect semantics

An Action is an independently authored behavior with an optional condition and an ordered, nonempty list of Effects. Effects are platform-defined executable primitives, not independent story-specific handlers. Action effects are ordered typed operations: set (assign a declared variable), navigate (select an existing page), notify (record player-visible feedback). The same action can be bound by different elements. No model call is necessary for execution. Validate references and values, apply to a temporary state, then commit state plus event atomically under the session gate. A disabled action or stale stateSequence causes no changes. Each successful action increments stateSequence once; dialogue does not increment it. Request IDs share a play-session scope across action and dialogue operations. Compare operation kind and normalized payload; successful duplicate requests return the prior result before mutable state preconditions, and mismatched reuse is a conflict. Enforce allowed actions through current page element bindings, element visibility and action conditions. Initial version does not let the LLM mutate play state.

### 2.7 Play sessions, events and dialogue

Starting play initializes a new session from a selected revision and its entry page/defaults. Navigation changes the current page, not the session identity. Independent sessions never share mutable state or Axiom dialogue IDs. ActionEvent records committed changes, action/element identity, sequence, request ID and visible feedback; it is an event record, not a second state authority. ContextTrace records the actual invocation association and inspection data, not additional conversation history. [D4 player runtime](design/player-runtime.md) defines action admission, sequence, idempotency, event and turn snapshot semantics. [D6 AI integration](design/ai-integration.md) defines context construction, shared Store deletion and Run correlation. Runtime and Axiom history are process-local together in this release.

## 3. Change protocol

Prefer small domain operations over arbitrary JSON Patch or replacing the entire work with model-generated JSON. Operations include set_title, upsert_character, set_opening, set_entry_page, upsert_variable, upsert_page, upsert_element, remove_element, upsert_action, upsert_worldbook_entry, upsert_asset. [D5 work editor design](design/work-editor.md) defines their semantics; upsert_page preserves existing elements and upsert_element replaces one full element while preserving its position. Introduce only operations required by the accepted initial scope; deleting referenced entities must be rejected unless all dependent references are repaired in the same batch.

An illustrative proposal for a local UI change (envelope generated by host, not trusted from the LLM). A targeted replacement may preserve the existing element ID or remove and add elements in one batch; in either case retain the existing Action ID and semantics:

```json
{
  "workId": "work_1",
  "baseRevisionId": "rev_2",
  "operations": [
    {"op": "remove_element", "pageId": "shop", "elementId": "deliver_button"},
    {
      "op": "upsert_element",
      "pageId": "shop",
      "element": {
        "id": "counter",
        "kind": "hotspot",
        "label": "Leave parcel",
        "actionId": "deliver",
        "rect": {"x": 0.3, "y": 0.55, "width": 0.4, "height": 0.2}
      }
    }
  ]
}
```

Tool schema can represent operations with a simple enum and typed fields supported by Axiom's JSON Schema subset; discriminated required fields and cross-reference rules are checked by the domain decoder/validator. Use the strictly decoded operation envelope in the agreed three-tool design; reconsider tool splitting only if T08 verifies a concrete schema/provider incompatibility and the revised contract is reviewed. Reject unknown fields and invalid combinations rather than widening the Kernel schema. Stage and validate the whole candidate; do not reject intermediate dangling references if the final batch repairs them. Compute a server-side diff and validation report; model-provided explanations are advisory.

Proposal state: pending -> applied | rejected | conflicted. Validation failures produce actionable errors and no pending proposal. Applied proposals store appliedRevisionId; retries never create duplicate revisions. A stale proposal remains inspectable but cannot apply. Store all validated candidate data and metadata; never recompute a proposal using the model at approval time. Revalidate before committing. Manual edits share the domain operation/validation and revision commit mechanisms; they follow the same revision precondition and validation but do not require an extra AI proposal approval. Unsaved manual edits are a browser-local buffer, not a separate persisted draft; AI always uses an exact saved base.

## 4. Validation and persistence

Work creation and revision commits require strict decoding, size/count limits, known schema version, unique and valid IDs, nonempty required fields, valid character/opening/entry page references, valid layout and element types, existing action and asset references, normalized finite scene geometry, compatible layout/element properties, valid visibleWhen conditions, valid typed variable defaults/conditions/effects, valid navigation destinations, and well-formed worldbook entries. Reject dangling references, unsupported operation types and invalid assets. No partial writes. The renderer and runtime must fail clearly if supplied unsupported schema versions, not guess.

Validation is a Loreframe domain responsibility. Axiom tool-schema validation is complementary and cannot establish resource existence, layout compatibility, state types or revision integrity. Validate complete candidates, not only individual model arguments. Preserve the previous playable revision on every failure.

SQLite core tables: works, work_revisions, change_proposals. Work format schemaVersion lives in definition_json; DB migration version is independent. Same-work foreign keys and atomic snapshot/head/proposal transactions enforce consistency. See [D7 persistence and API](design/persistence-api.md) for exact logical columns, idempotency and constraints. Restore older content as a new revision with current head as parent; never mutate prior snapshots. Historical play loads the exact selected revision.

Initial runtime data and dialogue history are ephemeral together. Record opening text as authored content shown in UI and provided as context data; it is not a fabricated historical model reply. Do not duplicate Axiom history. Use session/run references and committed history for player transcript display; action notifications are separate UI events. See [architecture](architecture.md) for context injection and lifecycle.
