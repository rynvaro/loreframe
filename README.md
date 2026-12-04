<div align="center">
  <img src="docs/assets/logo.svg" alt="Loreframe logo" width="120" />

  <h1>Loreframe</h1>

  <p><strong>An AI-native interactive storytelling engine.</strong></p>
  <p>Imagine worlds. Shape stories. Play possibilities.</p>
</div>

> **Status:** Early development. The project is currently in its design and initialization phase. The capabilities below describe the intended scope, not implemented features.

## What is Loreframe?

Loreframe is a project for creating, editing, and playing interactive stories with AI. It brings characters, world lore, dynamic scenes, interactions, and narrative state together in a structured work definition.

Rather than generating a new application for every story, Loreframe aims to let creators evolve a playable world through natural-language instructions and explicit, reviewable changes.

## Core capabilities

- **Story editor** — create and manage characters, scenes, actions, and world lore.
- **AI creation assistant** — propose structured changes to a work through natural language.
- **Player runtime** — render scenes, execute interactions, and maintain narrative state.
- **Worldbook** — inject relevant world knowledge into character dialogue when conditions are met.
- **Versioned works** — review, validate, and apply changes while preserving previous playable versions.

## Architecture

![Loreframe architecture overview](docs/assets/diagrams/overview.svg)

Loreframe owns application policy and work data; Axiom owns generic agent execution. The application-owned ContextModel wrapper implements Axiom's model port and delegates to the provider adapter after building the required context. Arrows show the main runtime call path rather than source dependencies.

See [Architecture](docs/architecture.md) for detailed boundaries and interaction flows.

## Design principles

- **Data-driven:** a structured work definition separates content from execution.
- **Composable:** the editor, AI assistant, and player runtime have explicit boundaries.
- **Creator-controlled:** AI proposes changes; creators decide what to apply.
- **Reproducible:** a saved immutable work revision remains independently playable.
- **Inspectable:** changes and model context should be observable and verifiable.

## Relationship to Axiom

Loreframe is intended to build on [Axiom](https://github.com/rynvaro/axiom), an independently maintained, embeddable agent execution kernel.

Axiom handles generic model and tool execution. Loreframe owns storytelling-specific data, editing policy, scene rendering, and player state. The two projects evolve independently.

## Initial roadmap

- [ ] Define the work model and its versioning contract.
- [ ] Implement a minimal player runtime and scene renderer.
- [ ] Integrate Axiom and a real model provider.
- [ ] Build the AI-assisted editing and change approval flow.
- [ ] Add worldbook matching and context inspection.
- [ ] Deliver an end-to-end playable example.

## Design documents

- [Product requirements](docs/requirements.md)
- [Architecture](docs/architecture.md)
- [Domain model](docs/domain-model.md)
- [Renderer design](docs/design/renderer.md)
- [Player runtime design](docs/design/player-runtime.md)
- [Work editor design](docs/design/work-editor.md)
- [AI integration design](docs/design/ai-integration.md)
- [Persistence and API design](docs/design/persistence-api.md)
- [Implementation plan and recommended engineering structure](docs/design/implementation-plan.md)
- [Roadmap and acceptance gates](docs/roadmap.md)

The D1–D8 design baseline was accepted and merged in PR #1; scoped follow-up refinements and implementation verification remain separate.

## Development

English is the sole language for project documentation and source-code comments. See [AGENTS.md](AGENTS.md) for contributor guidance.

For implementation, use the [recommended engineering directory and task dependencies](docs/design/implementation-plan.md#2-recommended-engineering-directory). Create packages as their responsibilities are implemented, not as empty scaffolding.

Development verification is local using reproducible Makefile targets and PR review evidence. GitHub Actions and hosted CI are not part of the development workflow. Real-provider checks are explicit opt-in tests.

The project is at an early stage. Setup instructions and runnable examples will be added as the initial implementation becomes available.
