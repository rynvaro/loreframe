# Work editor design

Status: **D5 accepted design baseline (PR #1)**. Refines FR-01/02/03/04/08 and AC-01 through AC-06 in [requirements](../requirements.md). Builds on the [domain model](../domain-model.md), [renderer](renderer.md), and [player runtime](player-runtime.md). Intended behavior, not an implementation claim.

## 1. Responsibilities and interface

![Work editor architecture](../assets/diagrams/work-editor.svg)

The editor produces and modifies valid WorkDefinitions. Manual forms and AI-assisted editing use the same domain operation interpreter, candidate validation and revision commit path. The creator agent may read and propose; it cannot approve, save, or publish. The repository owns durable revisions and proposals. The editor and player reuse the same renderer.

Use a resource explorer, selected resource/property editor, page preview, AI assistant/review panel, and toolbar for saving, selecting revisions and playing. A three-column desktop layout is a suggested arrangement, not a fixed UI specification. Provide structured forms for characters, opening, pages/elements, actions, variables/conditions and worldbook, and selection of approved assets. Keep fields typed and expose stable IDs and reference selections. No drag-and-drop design environment, custom script editor, or asset management platform is required.

## 2. Editing state and lifecycle

| Data | Authority / lifetime |
| --- | --- |
| Head revision | Saved immutable definition and current work head in the repository. |
| Edit buffer | Browser-local unsaved operations against one explicit base revision. |
| Staged candidate | Invocation-local candidate from a creator Run; not an approved or durable proposal. |
| ChangeProposal | Validated durable AI candidate, operations, diff and lifecycle status. |

The draft head means the currently saved revision; no independent persistent draft entity. The browser retains unsaved fields/operations, displays dirty state and warns before discarding or leaving. Reloading may lose unsaved edits. A historical revision is read-only until explicitly restored as a new revision. No autosave, collaborative editing or automatic merge in the initial scope.

Require save/discard before starting AI editing against the current head, applying a proposal, or switching away from a dirty buffer. The server binds each AI run to the exact saved base, not browser-local edits. Another client can still change the head; optimistic revision checks remain mandatory. Preserve unsaved operations after a failed save and offer explicit reload/re-edit rather than silently rebasing them.

## 3. Creating a work

A generic create form collects a title, initial character name/persona and authored opening text (and optional approved avatar). Construct a valid chat-only definition with generated stable character/page IDs, chat layout bound to the character, entryPageId set to that page, and empty actions/variables/worldbook/assets where appropriate. Validate before atomically creating Work and its first revision. The result must be playable immediately with a configured model.

Do not store an invalid empty work or hardcode a particular story. The Quiet Bookshop is an independent development/verification fixture, not a second required game. The final acceptance work is authored with the actual platform; changing the story must not require modifying platform code.

## 4. Shared domain change protocol

Use a bounded ordered batch of typed domain operations, not arbitrary JSON Patch or model-authored replacement of the entire definition. Work ID and base revision are host/creator request scope, not model-selected scope.

| Operation | Semantics |
| --- | --- |
| set_title | Replace the title. |
| upsert_character | Insert or replace the character under its stable ID. |
| set_opening | Replace opening data. |
| set_entry_page | Set the entry page reference. |
| upsert_page | Create a page with an empty element collection, or replace its page-level configuration while preserving existing elements. |
| upsert_element | Insert or replace the full element under its page-local ID. Preserve its position when replacing; append when inserting. |
| remove_element | Remove an explicitly identified element from its page. |
| upsert_action | Insert or replace the complete action. |
| upsert_variable | Insert or replace the typed variable definition. |
| upsert_worldbook_entry | Insert or replace the entry. |
| upsert_asset | Insert or replace a reference to an approved immutable asset. |

Other typed removals are introduced only when needed by accepted authoring flows; reject deletion with unrepaired dependencies. Do not use an upsert_page call to implicitly delete all elements. A local element replacement can retain its ID and actionId; a remove/add batch can also preserve the action identity. Do not add generalized operation scripting or a tool per component. D6 determines tool schema representation.

Apply operations in order to a copy of the exact immutable base. Reject unknown operation names, malformed fields and invalid targets; evaluate final cross-resource invariants after the complete batch so references can be created/repaired together. An invalid batch cannot partially change saved data. The validator is the same for manual edits, AI candidates and initial creation. Enforce payload/resource limits and stable ID/reference rules.

Example: changing an existing button into a hotspot uses one upsert_element carrying the same element ID and actionId, the new kind, label and normalized rect; no modification of the referenced action is necessary.

## 5. Manual save

Read the exact base revision, apply the buffer's operations to an independent candidate, validate it, compute changes, and atomically insert a new immutable revision and compare-and-set the work head. Save is the creator's explicit confirmation; it does not require a separate AI proposal. On error, preserve the saved head and the local buffer; return structured errors. A stale base requires explicit reconciliation. [D7 persistence and API](persistence-api.md) defines the transaction and request retry contract.

## 6. AI editing and proposals

Start a creator Run against an exact saved revision. Read-only tools locate current resources; propose_changes submits a complete operation batch. Stage the candidate, validate the final definition and compute a server-side diff. One final candidate per Run: later valid batches replace earlier candidates against the same base; invalid attempts clear the staged candidate. A failed/cancelled Run or successful free-text response without a valid staged candidate does not create a pending proposal. Distinguish a normal answer without any proposal attempt from a completed Run whose final proposal attempt failed: report the latter as an explicit invalid/no-valid-candidate outcome with safe actionable diagnostics, never as a successful edit. Only persist a valid candidate when the Run is successfully terminal. Persist the exact candidate; do not regenerate it at approval.

The creator reviews the changes and validation results, optionally previews the candidate, then explicitly applies or rejects. Apply is a separate application operation, never a model tool. Atomically recheck the work/base, proposal status and candidate validity, insert a new immutable revision, compare-and-set head, and mark applied with the revision ID. An applied proposal retry returns that same revision; rejected or conflicted proposals cannot be applied. A stale base becomes conflicted and requires a new proposal. No automatic rebase. A storage failure rolls back all durable changes, not just the head pointer.

Durable proposal status: pending -> applied | rejected | conflicted. All three outcomes are terminal. Staged candidates are not persisted pending proposals. Invalid candidates return actionable validation errors and are not approvable. Pending proposals remain inspectable after reopening/restart. [D6 AI integration](ai-integration.md) specifies PublicError for safe rejected proposals and terminal transcript correlation of the last propose_changes attempt, including schema rejection before executor entry.

## 7. Diff and review

Compute the diff on the server from base and validated candidate, not model claims. Identify resources by kind, stable resource ID (and parent page ID for elements), added/updated/removed status, before/after values and affected field paths. Detect element order changes because they affect layout/stacking. Use deterministic ordering and structured comparison of typed data, not arbitrary textual Git-style patching. Include unchanged action identity when useful to explain a local UI modification. The model's explanation is advisory, not the actual review evidence.

A review panel identifies the base revision, changed resources, validation status and candidate preview. Apply/reject controls refer to the exact durable proposal ID. Do not auto-apply on model completion, user navigation or preview.

## 8. Preview and play

Reuse the D3 PageView projection and renderer. Preview saved revision, valid manual candidate or the exact validated durable proposal candidate with initial/default variables. Any proposal status (pending/applied/rejected/conflicted) can be inspected and previewed; include base revision and status in the source label. Report validation/asset failures explicitly. Preview does not grant approval authority; only pending proposals can be applied. The backend constructs/validates transient manual candidates and returns a projection without writing a revision or creating a play session. Invalid candidate errors map to the resource editor; do not pretend invalid content is playable. Mark the preview source clearly (saved revision or candidate), never assign a nonexistent revision ID to unsaved data. [D7 persistence and API](persistence-api.md) specifies the source-tagged preview envelope.

In preview, selection is an editor-owned interaction even for a visible gameplay-disabled element (via selection overlay or resource explorer); no action executes and chat input is disabled. Show hidden authored resources through the explorer/selection overlay without changing normal page visibility. Real play starts a separate session pinned to an already saved revision, with actual actions and dialogue. Studio opens the selected saved revision in a separate player tab without changing or discarding the editor buffer. Starting or restarting from that tab uses the same pinned revision. To play current edits, save them first and open the new revision. Historical saved revisions remain playable. No second simulated gameplay engine.

## 9. Versions and restoration

Every valid committed save or applied proposal produces an independently playable revision. List revisions, show the head, allow reading and playing a selected historical revision. To restore older content, create a new revision from that immutable snapshot with the current head as parent, guarded by the same expected-head precondition. Never mutate a historical revision or move the head backwards. No separate Publication entity or commercial publishing workflow.

## 10. Failure behavior

Provide structured errors with code, resource identity/field path and actionable message. Examples: invalid_reference at pages.living_room.elements.food_interaction.actionId; unsupported layout/kind; stale_revision; no_valid_candidate; model_failed; proposal_terminal; storage failure. Do not expose secrets or internal stack traces. Preserve prior playable versions on every failed change. Show errors to the author and, when appropriate, to the creator tool so the model can correct its next batch. A failed agent attempt is not a successful proposal.

## 11. Implementation organization

Keep domain operations, validation, conditions, candidate service, proposals, diff and revision/repository interfaces in internal/work; SQLite implementation in internal/storage; scoped Axiom tools and composition in internal/agent; HTTP in internal/httpapi. Frontend editor owns resource navigation, typed forms, edit buffer, preview controller, assistant panel, review and revision history, reusing web/src/renderer. File names and split are implementation choices, not mandatory empty abstractions.

## 12. Verification

| ID | Acceptance check |
| --- | --- |
| E-01 | Create a valid playable initial work using the editor. |
| E-02 | Save and reopen a work. |
| E-03 | Locate and edit pages/worldbook and other scoped resources. |
| E-04 | Manual/AI changes use shared operations and validation. |
| E-05 | Batches are atomic; invalid final references leave the saved work intact. |
| E-06 | Diff matches actual resource/field/order changes. |
| E-07 | AI cannot alter the head before approval. |
| E-08 | Rejection leaves the work unchanged. |
| E-09 | Stale manual save/proposal application is rejected without silent rebase. |
| E-10 | Repeated apply creates no duplicate revision. |
| E-11 | Invalid candidates provide actionable errors and can be corrected. |
| E-12 | Saved/candidate preview reuses rendering and cannot mutate live play. |
| E-13 | Historical revisions remain playable and restoration creates a new head. |
| E-14 | Saved works and pending proposals remain inspectable after restart. |
| E-15 | Failed Run or no valid final candidate produces no approvable proposal. |

Test operation semantics and candidate validation without a model; test transaction failures, concurrent head changes, duplicate approval, and browser dirty-state/preview/reopen behavior. Verify creator-agent integration using real provider calls in the acceptance flow. No implementation or runtime claims until verified.
