# Architecture and evaluation guide

This guide summarizes the implemented product at the December 7, 2026 baseline
([#112](https://github.com/rynvaro/loreframe/pull/112)). See the
[roadmap](roadmap.md) for outstanding acceptance gates. Merged implementation
and maintainer-reported demonstration evidence are not a substitute for
independent end-to-end verification.

## Architecture and data ownership

![Architecture overview](assets/diagrams/overview.svg)

Loreframe is a Go service with a React/TypeScript client and SQLite storage.
The Studio and Player share the authored work contract and rendering
capabilities. Axiom is an independent dependency for model/tool execution;
Loreframe owns domain policy, approval, player actions and context enrichment.

![Domain model](assets/diagrams/domain-model.svg)

- **Work / WorkRevision / WorkDefinition:** work identity, editable head and
  immutable saved snapshots of characters, pages, elements, actions, variables,
  worldbook entries and asset references.
- **ChangeProposal:** typed operations, candidate, diff and base revision.
  Only the host can apply a validated proposal after explicit approval.
- **PlaySession:** independent runtime state pinned to one revision; the
  renderer consumes the derived page view rather than executing authored code.
- **Assets:** stable resource references; System, Shared and Story scopes govern
  discovery and binding. Existing revision references retain their identity.
- **Agent and context:** Axiom executes bounded model/tool runs. Loreframe
  selects relevant worldbook knowledge and builds the model request; neither
  the model nor the renderer owns the saved work head.

## From a creator instruction to playable content

![Creator proposal flow](assets/diagrams/creator-flow.svg)

1. The creator asks the assistant to add a scene or modify an interaction.
2. The assistant discovers resources in the current work and permitted asset
   scope; ambiguity can require explicit asset selection.
3. Typed operations build a candidate against the saved base revision. The
   domain validator checks references, types and capabilities.
4. Studio presents the proposal and candidate preview for review.
5. Explicit approval rechecks the base and candidate, atomically saves a new
   revision and advances the head. Invalid or stale changes cannot silently
   overwrite the saved work.
6. The player opens the selected revision, derives its page view and executes
   declared actions against its own runtime state. Older revisions remain
   independently playable.

## Two design tradeoffs

**Structured data instead of generated application code.** A constrained
page/element/action model makes validation, shared rendering and targeted
changes predictable, at the cost of limiting arbitrary new behaviors to
supported capability types.

**Explicit approval and immutable revisions instead of autonomous mutation.**
Review and compare-and-commit introduce an extra step and snapshot storage,
but protect the saved work and preserve reproducible revision-level playback.
The AI has no direct apply permission.

## Example: add a beach scene

Choose or upload an approved background, bind its asset reference in the work,
create a scene Page, add Elements and Actions that navigate into and out of the
scene, and optionally add a worldbook entry or state-dependent interaction.
Use existing typed creator operations or manual forms, preview the candidate,
approve it and open the new saved revision. No new endpoint or renderer code
is necessary when reusing supported layouts, elements and effects.

A genuinely new layout, component or effect needs an extension to the typed
domain contract and validation, the creator capability descriptions, relevant
API projections, and the corresponding renderer or player implementation.
Add unit and integrated tests for that extension.

## Running and verifying

Follow the [README setup](../README.md#setup) and [standalone release
guide](design/standalone-deployment.md). Configure a real model to exercise
creator and character dialogue. For a saved work, use Studio Versions or an
explicit revision play URL to compare the initial, edited and final versions.
Each selected revision is a separate playable snapshot; this is not a claim
of durable in-flight model execution or arbitrary saved player progress.

Rehearse scene creation, targeted interaction edits, worldbook match/miss
with sanitized context inspection, invalid or stale proposal recovery, and
historical playback. The final recording and hosted revision links can be
provided separately. [T14](https://github.com/rynvaro/loreframe/issues/23)
tracks the complete acceptance evidence and remains open at this baseline.

Detailed references: [Architecture](architecture.md),
[Domain model](domain-model.md), [AI integration](design/ai-integration.md),
[asset library](design/asset-library.md), [product map](design/product-map.md).
