# Product requirements

Status: accepted requirements for the merged design baseline. Implementation is not yet complete. See [architecture](architecture.md), [domain model](domain-model.md), and [roadmap](roadmap.md).

## 1. Product definition

Loreframe is an AI-native interactive storytelling creation and runtime platform. Creators define interactive works through manual editing and natural-language assistance; players experience those works through character dialogue, scene exploration, actions, and feedback.

The platform is the product. A work is independently authored content and rules, not a separate application or story-specific frontend program. A play session is one independent experience of a selected work revision. Editing a work must not change an existing session's pinned revision.

## 2. Roles and scope

- **Creator:** creates and reopens works, defines characters and world knowledge, edits pages and interactions, reviews AI proposals, and previews or plays selected revisions.
- **Player:** enters a work, freely converses with a character, navigates scenes, interacts with elements, and observes the consequences of actions in the same session.

These are product roles, not an authentication or authorization system. The initial deployment is a local single-user application supporting independent play sessions. Public deployment requires authentication, authorization and isolation.

The first release includes structured manual editing, AI-assisted editing, text dialogue with a real model, two-dimensional scenes, reusable actions, state-dependent presentation, conditional worldbook entries, revision management, approval and inspection. A form-based editor is sufficient; a general-purpose drag-and-drop canvas is not required.

Future extensions may include a narrative graph, autonomous NPC actions, multi-character interaction, movement, voice, digital avatars, 3D scenes, AI-generated assets, custom components, long-term memory and durable play progress. Accounts, marketplace, social features, recommendations, payments, production multi-tenancy and distributed deployment are outside the initial scope. Future extensions must not impose speculative abstractions on this release.

## 3. Functional requirements

Requirements have stable identifiers for design, issue and test traceability. These describe observable capabilities; implementation contracts belong in the design documents.

### FR-01 — Work management

| ID | Requirement |
| --- | --- |
| FR-01.1 | Create a work. |
| FR-01.2 | Save a work. |
| FR-01.3 | Reopen an existing saved work. |
| FR-01.4 | Locate, inspect and edit work resources. |
| FR-01.5 | Select an exact revision for play. |

### FR-02 — Work authoring

Creators can define characters (identity, persona and background), opening content, entry page, pages, layouts, components, actions, variables and defaults, conditions, worldbook entries and assets. A creator must be able to locate and modify existing resources, not merely generate new works. Manual structured forms are sufficient. The same content model serves manual authoring, AI editing and play.

### FR-03 — AI-assisted authoring

| ID | Requirement |
| --- | --- |
| FR-03.1 | Understand the current work. |
| FR-03.2 | Discover or receive supported component and action capabilities. |
| FR-03.3 | Locate the resources affected by an instruction. |
| FR-03.4 | Propose additions and targeted modifications to authored data. |
| FR-03.5 | Show the proposed changes, affected resources and validation results. |
| FR-03.6 | Apply a proposal only after explicit creator approval. |
| FR-03.7 | Explain invalid changes and allow a corrected proposal. |

AI edits work data, not platform source code. An invalid or unapproved proposal must not modify the saved work.

### FR-04 — Scene rendering

| ID | Requirement |
| --- | --- |
| FR-04.1 | Render pages dynamically from work definitions without rebuilding the platform. |
| FR-04.2 | Support a chat layout and a distinct two-dimensional scene layout. |
| FR-04.3 | Render basic display elements such as text and images. |
| FR-04.4 | Support buttons and spatial hotspots as interaction entry points. |
| FR-04.5 | Change element presentation in response to declared play state. |
| FR-04.6 | Present both layouts at mobile phone widths with usable interaction targets. |
| FR-04.7 | Support page preview in the editor. |

Chat provides a conversation feed, composer and interaction entries. Scene provides background art, positioned elements and hotspots. The two layouts use the same work and action semantics. Artwork is replaceable content; the renderer must not know story-specific objects or variable names.

### FR-05 — Gameplay and interaction

| ID | Requirement |
| --- | --- |
| FR-05.1 | Create independent play sessions. |
| FR-05.2 | Initialize declared game state. |
| FR-05.3 | Execute actions bound to elements. |
| FR-05.4 | Navigate between pages. |
| FR-05.5 | Update game state through actions. |
| FR-05.6 | Enforce declared action conditions. |
| FR-05.7 | Record action results and present feedback. |
| FR-05.8 | Preserve state and conversation identity across page navigation. |

An action is an independent authored behavior. A button and a hotspot can invoke the same action without duplicating its effects. State is authoritative in the runtime, not inferred from generated dialogue. The initial character model cannot directly mutate state.

### FR-06 — Character dialogue

| ID | Requirement |
| --- | --- |
| FR-06.1 | Display authored opening content. |
| FR-06.2 | Accept free-form player messages. |
| FR-06.3 | Generate character replies with a real model. |
| FR-06.4 | Preserve multi-turn conversation history. |
| FR-06.5 | Provide relevant current game state to the model. |
| FR-06.6 | Provide relevant player action results to the model. |
| FR-06.7 | Report model failures clearly without fabricating successful replies. |

Player messages trigger dialogue calls in the initial release. Scheduled proactive messages, autonomous actions and model-controlled game state are not required.

### FR-07 — Worldbook

| ID | Requirement |
| --- | --- |
| FR-07.1 | Create and edit independent worldbook entries. |
| FR-07.2 | Define activation conditions. |
| FR-07.3 | Evaluate entries against current player input and declared state conditions. |
| FR-07.4 | Include eligible entries in the current model context. |
| FR-07.5 | Enable or disable individual entries. |
| FR-07.6 | Inspect match results and reasons. |
| FR-07.7 | Inspect the actual outgoing model context in local debug mode. |

Worldbook entries are creator-authored knowledge, distinct from conversation history and mutable play state. Deterministic keyword and state matching is sufficient. No embedding or vector database is required. A non-match means the entry is not newly injected for that turn; it does not guarantee the model has forgotten information from earlier dialogue.

### FR-08 — Version and change management

| ID | Requirement |
| --- | --- |
| FR-08.1 | Preserve historical revisions. |
| FR-08.2 | List available revisions. |
| FR-08.3 | Show before-and-after differences for proposed changes. |
| FR-08.4 | Accept or reject AI proposals explicitly. |
| FR-08.5 | Detect conflicting or stale modifications. |
| FR-08.6 | Preserve playable work data after failed changes. |
| FR-08.7 | Play a historical revision independently. |
| FR-08.8 | Reopen the final saved work and continue editing a page or entry. |

## 4. Non-functional requirements

| ID | Requirement | Acceptance constraint |
| --- | --- | --- |
| NFR-01 | Generality | No story-specific business rules in platform code. |
| NFR-02 | Consistency | State, action results and context reflect the same admitted turn snapshot. |
| NFR-03 | Extensibility | New content uses existing primitives; new primitive types have explicit extension points. |
| NFR-04 | Control | AI changes are validated and explicitly approved. |
| NFR-05 | Traceability | Inspect revisions, proposals, action results and model context. |
| NFR-06 | Durability | Works and revisions survive restart; play progress and dialogue may be process-local together. |
| NFR-07 | Isolation | Independent play sessions do not share mutable state or dialogue history. |
| NFR-08 | Safety | Do not execute arbitrary model-generated code; keep credentials server-side and redact inspection data. |
| NFR-09 | Testability | Core domain rules can be tested without a model. |
| NFR-10 | Deployability | Provide startup, model configuration and verification instructions. |
| NFR-11 | Maintainability | Explicit ownership, minimal dependencies and no duplicate authoritative data. |

No unsupported throughput or latency target is assumed. Establish measurable performance goals when a real workload warrants them.

## 5. Product acceptance

Use a single authored reference work with a character, a private-message entry page and an interactive room. The following labels denote acceptance stages, not mandated revision identifiers.

| ID | Scenario | Observable result |
| --- | --- | --- |
| AC-01 | Initial work | Create and save a chat-only work in the editor; play and converse with a real model. |
| AC-02 | AI scene addition | Ask the AI to add a room, entry and interaction; inspect and approve the proposal; play chat → room → action → original chat; the next model turn uses the action result and conversation history. |
| AC-03 | Local interaction change | Ask AI to replace a button with a spatial hotspot; retain the existing action identity; approve and repeat the complete flow. Both page layouts are usable at phone width. |
| AC-04 | Worldbook change | Ask AI to add or modify an independent entry and its conditions; test matching and non-matching inputs; inspect actual outgoing model messages. The final revision includes both scene and lore changes. |
| AC-05 | Failure and recovery | Attempt an invalid or stale change; inspect the error, correct it and confirm that the previous playable revision is intact. |
| AC-06 | Reopen and version playback | Reopen the final work, locate and edit an existing page or worldbook entry, and play the initial, scene and final revisions independently. |
| AC-07 | Generality | Load a small independent work with different characters, artwork, pages and actions through the same runtime without story-specific code. |

AC-07 is an internal generality test, not a second fully developed game. Development fixtures may be written directly as structured data, but the reference acceptance work must be created and modified using the actual editor and AI workflow.

Deliver runnable source, startup and model configuration instructions, verification steps, a concise architecture explanation with a flow or sequence diagram, design tradeoffs, an extension example, and recorded or screenshot-based evidence of the actual creation and play flows. Do not present mock responses as successful real-provider runs.

## 6. Traceability

| Acceptance scenario | Functional requirements |
| --- | --- |
| AC-01 | FR-01, FR-02, FR-06 |
| AC-02 | FR-03, FR-04, FR-05, FR-06, FR-08 |
| AC-03 | FR-02, FR-03, FR-04, FR-05, FR-08 |
| AC-04 | FR-03, FR-06, FR-07, FR-08 |
| AC-05 | FR-03, FR-08 |
| AC-06 | FR-01, FR-02, FR-08 |
| AC-07 | FR-02, FR-04, FR-05, NFR-01 |

## 7. Design and implementation process

Complete the overall design and critical contracts before implementation task breakdown. Determine task ordering from actual dependencies, complexity and verification needs, not a preference for early visual feedback. Use integration slices as verification gates rather than a substitute for design.

The design sequence is requirements, domain model, renderer, player runtime, work editor, AI integration, persistence and API, then implementation planning. The overall architecture is established alongside these stages as a cross-cutting design document, not a separate additional stage. Review existing design material rather than duplicating it. Each implementation issue should identify its scope, dependencies, applicable requirements, constraints, acceptance criteria and tests. The design baseline must be reviewed before implementation begins.
