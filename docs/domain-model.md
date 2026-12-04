# Domain model

Status: **proposed**. This document defines semantic ownership and initial invariants; exact Go structs and JSON Schema are implementation work.

## 1. Identities and ownership

| Entity | Key fields / relationships | Owner |
| --- | --- | --- |
| Work | id, title, headRevision | Work repository |
| WorkRevision | workId, revisionId, parentRevisionId, schemaVersion, definition, createdAt | Work repository, immutable |
| WorkDefinition | characters, opening, entryPageId, pages, actions, variables, worldbook, assets | Versioned authored data |
| Character | id, name, persona, optional avatar | Work definition |
| Page | id, title, layout, elements | Work definition |
| Element | id, kind, layout props, optional actionId | Page |
| Action | id, optional condition, typed effects | Work definition |
| WorldbookEntry | id, enabled, keywords, optional state conditions, content | Work definition |
| ChangeProposal | id, workId, baseRevisionId, candidate, operations, diff, validation, status, appliedRevisionId | Change manager |
| PlaySession | id, workId, revisionId, currentPageId, variables, stateSequence, dialogueSessionId | Game runtime (process-local) |
| ActionEvent | playSessionId, sequence, actionId, elementId, state changes, visible text, requestId | Game runtime |
| Dialogue history | Axiom SessionID, canonical committed messages | Axiom store (process-local) |
| ContextTrace | RunRef, invocation, revisionId, stateSequence, matched IDs, sanitized messages, attempt status | Loreframe debug trace |

Stable, work-local IDs for characters/pages/actions/entries and page-local element IDs; never use array indices as identity. Version IDs are opaque. WorkDefinition is separate from runtime state and Axiom's Run/Session. No mutation of immutable snapshots.

```mermaid
erDiagram
    WORK ||--|{ REVISION : contains
    REVISION ||--|| DEFINITION : snapshots
    DEFINITION ||--|{ PAGE : defines
    PAGE ||--o{ ELEMENT : contains
    ELEMENT }o--o| ACTION : references
    DEFINITION ||--o{ ACTION : defines
    DEFINITION ||--o{ WORLDBOOK_ENTRY : defines
    REVISION ||--o{ PLAY_SESSION : pins
    PLAY_SESSION ||--o{ ACTION_EVENT : records
    PLAY_SESSION ||--|| DIALOGUE_SESSION : maps_to
    WORK ||--o{ PROPOSAL : receives
```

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
  "assets": {"shop_art": {"kind": "image", "path": "assets/bookshop.svg"}}
}
```

Assets are approved local bundled paths or managed asset IDs, not arbitrary filesystem paths or executable HTML. SVG assets must be trusted/sanitized and displayed as images. Do not allow model-supplied scripts, raw HTML, JS expressions or remote fetch instructions.

Page layouts: chat (character binding, standard conversation feed and composer) and scene (responsive image/background and positioned hotspots). Text, image, button and hotspot are renderer primitives; chat layout supplies its standard feed/composer. Use normalized hotspot coordinates relative to the displayed scene image, preserving its aspect ratio; support accessible names, keyboard focus and mobile hit targets. Buttons/hotspots both resolve actionId via the server; moving the interaction from a button to a hotspot changes only the page element binding. Asset rendering and state-dependent feedback should work without story-specific client branches.

Conditions are deliberately small: conjunction of typed equality predicates over declared variables; no expression interpreter. An absent condition is true. Worldbook matching: enabled entry AND (any case-insensitive literal keyword occurs in current raw input) AND all declared state predicates pass. Require nonempty keywords in v0.1. Match Unicode text consistently, sort by stable ID, and enforce documented bounds; reject oversized works rather than silently truncating matched entries. A later explicit always-on mode can be added if required. Match and injection are distinct trace fields.

Action effects are ordered typed operations: set, navigate, notify. Validate references and values, apply to a temporary state, then commit state plus event atomically under the session gate. A disabled action or stale stateSequence causes no changes. Idempotency keys scoped to a play session ensure duplicate clicks with the same request ID and payload return the prior result; mismatched reuse is a conflict. Enforce allowed actions through current page element bindings and their conditions. Initial version does not let the LLM mutate play state.

## 3. Change protocol

Prefer small domain operations over arbitrary JSON Patch or replacing the entire work with model-generated JSON. Examples: upsert_character, set_opening, upsert_variable, upsert_page, upsert_element, remove_element, upsert_action, upsert_worldbook_entry, upsert_asset. Only introduce operations used by the first vertical slice; deleting referenced entities must be rejected unless all dependent references are repaired in the same batch.

An illustrative proposal for a local UI change (envelope generated by host, not trusted from the LLM):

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

Tool schema can represent operations with a simple enum and typed fields supported by Axiom's JSON Schema subset; discriminated required fields and cross-reference rules are checked by the domain decoder/validator. Prefer separate typed operation tools or a strictly decoded operation envelope if the subset cannot express a union. Reject unknown fields and invalid combinations rather than widening the Kernel schema. Stage and validate the whole candidate; do not reject intermediate dangling references if the final batch repairs them. Compute a server-side diff and validation report; model-provided explanations are advisory.

Proposal state: pending -> applied | rejected | conflicted. Validation failures produce actionable errors and no pending proposal. Applied proposals store appliedRevisionId; retries never create duplicate revisions. A stale proposal remains inspectable but cannot apply. Store all validated candidate data and metadata; never recompute a proposal using the model at approval time. Revalidate before committing. Manual edits follow the same revision precondition and validation.

## 4. Validation and persistence

Work creation and revision commits require strict decoding, size/count limits, known schema version, unique and valid IDs, nonempty required fields, valid character/opening/entry page references, valid layout and element types, existing action and asset references, normalized finite hotspot geometry, valid typed variable defaults/conditions/effects, valid navigation destinations, and well-formed worldbook entries. Reject dangling references, unsupported operation types and invalid assets. No partial writes. The renderer and runtime must fail clearly if supplied unsupported schema versions, not guess.

SQLite tables: works (head revision pointer), revisions (work ID, parent ID, schema version, JSON snapshot), proposals (base, JSON operations/candidate, status, applied revision). Foreign keys and a single transaction for snapshot insertion + compare-and-set head + proposal update. Validate that all referenced revisions belong to the same work. Store the full snapshot rather than reconstructing history from patches. A saved revision is editable by creating a new revision from the active head; restoring older content creates a new head rather than moving or mutating historical records. Historical play loads the exact selected revision.

Initial runtime data and dialogue history are ephemeral together. Record opening text as authored content shown in UI and provided as context data; it is not a fabricated historical model reply. Do not duplicate Axiom history. Use session/run references and committed history for player transcript display; action notifications are separate UI events. See [architecture](architecture.md) for context injection and lifecycle.
