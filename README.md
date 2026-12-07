<div align="center">
  <img src="docs/assets/logo.svg" alt="Loreframe logo" width="120" />

  <h1>Loreframe</h1>

  <p><strong>An AI-native interactive storytelling engine.</strong></p>
  <p>Imagine worlds. Shape stories. Play possibilities.</p>
</div>

> **Status:** T01–T11 merged (11 of 14 tasks). The work/revision services, player runtime, character dialogue/worldbook, creator proposals, shared renderer, work/preview and session APIs, shared admission and application composition are implemented. The loopback Go service serves the built frontend, which is still a renderer fixture harness rather than a complete editor/player. T12–T14 remain: editor, player and end-to-end acceptance. See the [roadmap](docs/roadmap.md) for verification evidence and outstanding checks.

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

## Implementation status

- [x] T01–T06: project initialization, authored work/catalog, change engine, SQLite work services, player runtime/PageView, Axiom foundation.
- [x] T07–T09 and T11: character dialogue/worldbook ([#36](https://github.com/rynvaro/loreframe/pull/36)), creator proposals ([#37](https://github.com/rynvaro/loreframe/pull/37)), work/preview API ([#38](https://github.com/rynvaro/loreframe/pull/38)) and shared renderer ([#39](https://github.com/rynvaro/loreframe/pull/39)).
- [x] T10: creator and player session API, shared admission, reconciliation and same-origin service composition ([#41](https://github.com/rynvaro/loreframe/pull/41)).
- [ ] T12–T13: editor and player UI, with shared System/Light/Dark appearance.
- [ ] T14: end-to-end playable example and real-provider acceptance.

Task completion means the scoped implementation PR is merged; it does not establish that later integration checks have passed. The remaining execution order is T12 → T13 → T14. See the linked issues in the implementation plan for the calibrated integration requirements.

The earlier combined-main regression at `ce067e5` was maintainer-reported successful on 2026-12-05.

The T10 [PR #41](https://github.com/rynvaro/loreframe/pull/41) is merged at [3caffb3](https://github.com/rynvaro/loreframe/commit/3caffb3e7c9b6057bdcfb1ed83298ecaecd70840). Its Git tree was independently verified identical to reviewed head `61fffd7`. The PR reports 513 Go tests, scoped agent/admission/player/httpapi race checks, 95 Vitest tests, 9 Playwright tests, build/vet/lint and 22+9 actual-binary/SQLite/fake-provider startup and restart smoke checks passing. Separately, the maintainer reported on 2026-12-05 that the requested post-merge regression on main `3caffb3` completed without errors: Go build/vet, `go test ./... -count=3`, `go test -race ./...`, lint, production web build, Vitest and Playwright. This is maintainer-reported execution evidence; raw logs were not independently captured and the reviewer did not rerun the commands. Configured real-provider and integrated product acceptance remain T14.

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

## Setup

Prerequisites: Go 1.26 and Node 20.19+ (or 22.12+). No C toolchain is required.

```sh
make run-app
```

Open [the player gallery](http://127.0.0.1:8080/) or [Creator Studio](http://127.0.0.1:8080/studio).
The command installs frontend dependencies from the lockfile, builds the frontend
and Go binary, then runs one foreground service serving the UI and API on the
same address. Press Ctrl-C to stop it. Rerun the command to pick up source changes.

Other local commands:

```sh
make build             # backend binary ./loreframe
make test              # Go tests
make vet               # go vet
make run               # build and start the backend without rebuilding the frontend
make web-build         # frontend production build (web/dist)
make web-check         # TypeScript check
```

Configuration is environment based; the service never loads a `.env` file.
`.env.example` lists the variables (loopback address, database path, LLM base
URL, model and key) for reference. Either pass them inline:

```sh
LOREFRAME_ADDR=127.0.0.1:8080 LOREFRAME_DB_PATH=./data/loreframe.db make run-app
```

or export them first (`set -a; source .env; set +a`). Defaults work without
live credentials; `LLM_API_KEY` may stay empty for local builds and tests that
do not call a live provider. Frontend dependencies install from the lockfile
(`npm ci`); intentional dependency updates use `npm install` outside the
Makefile targets.

To diagnose a failing Studio creator turn on the actual work, start with
`LOREFRAME_CREATOR_DIAGNOSTICS=1 make run-app`, reproduce the turn, and look
for the terminal lines starting with `CREATOR_DIAG` and `CREATOR_DIAG_STEP`.
The summary includes the Run ID, step budget, ordered outcomes, lookup counts,
and bounded validation categories. The
[per-step rows](docs/design/creator-activity.md#local-step-diagnostics) add
timing and first-occurrence references. Search terms are omitted unless
separately opted in with `LOREFRAME_CREATOR_DIAGNOSTICS_QUERY=1`. No other tool
arguments, result bodies, prompts, provider payloads, credentials, or work
resource IDs are logged. Creator diagnostics are off by default and separate
from player request tracing.

## Work domain model and asset catalog

`internal/work` owns the canonical authored work contract: `WorkDefinition`
types, strict JSON decoding (size limit, duplicate keys, unknown fields,
trailing data), typed variable values and conditions, layout/component/effect
capability descriptors and complete reference validation. Validation collects
structured errors (`code`, JSON `path`, message) instead of failing fast.
`internal/assets` owns the approved catalog: `assets/catalog.json` plus
immutable SVG files, verified at load by path containment, SHA-256 digest,
dimensions and anchors.

The canonical fixture is `testdata/works/quiet-bookshop/work.json`; it
validates against the repository catalog. Additional valid and invalid JSON
fixtures live in `internal/work/testdata/` and are exercised by table-driven
tests, including duplicate keys, dangling references, invalid geometry,
unsupported layouts/schema and unsafe or missing assets.

Checks verified at this layer: R-03 (invalid kinds, fields, references and
layout/placement combinations are rejected), R-09 and S-09 (missing, corrupt
or traversing assets fail clearly; digests pin approved bytes), S-13 for work
schema versions, and the backend half of R-11 (descriptors and validator
agree by construction; the frontend half is implemented by T11). Historical
revision retention and DB schema versions are now implemented by T04.

## Implemented backend foundations

- `internal/work`: owned typed operation batches, final candidate validation, deterministic bounded diffs and work/revision/proposal services.
- `internal/storage`: SQLite migrations, immutable revisions, atomic head compare-and-set, proposal approval/rejection, durable request-only and exact-origin replay, bounded list pages.
- `internal/player`: pinned revision sessions, atomic actions, shared action/message request records, lifecycle fencing and display-safe PageView. Golden examples: [`chat.json`](internal/player/testdata/pageview/chat.json) and [`shop.json`](internal/player/testdata/pageview/shop.json). Dialogue integration, committed feed and terminal reconciliation are implemented; deterministic tests do not establish live model behavior.
- `internal/agent`: pinned Axiom runtime, request enrichment wrapper, provider bounds and opt-in trace foundation. Character/creator workflows, bounded outcome retention, durable proposal replay and safe trace inspection are implemented; creator detailed traces remain disabled.

- `internal/admission`: shared creator/player session and Run admission, retention accounting and cleanup.
- `internal/httpapi`: strict work/preview/session DTOs, canonical JSON fixtures, typed errors, paginated feed/traces and loopback Host/Origin protection.

The executable loads the approved catalog, migrates SQLite, composes the application services and serves the built `web/dist` from the same loopback origin. The frontend provides the player gallery, Creator Studio and saved-work player. `/healthz` remains available. With no configured `LLM_MODEL`, backend work/action operations remain available without model calls; AI creator and character dialogue operations require a configured model. Keep API keys server-side.

## Dependency pins

- Axiom is pinned in `go.mod` to the reviewed source-inspection baseline
  [`effbb06`](https://github.com/rynvaro/axiom/commit/effbb069c3230f452343f293394d84ca0722e28d)
  as a direct require, imported by `internal/agent`. T06 verified the pin:
  the pinned commit is code-identical to Axiom main `a7facc7` (only docs
  differ), Axiom's own test suite passes on that main, and
  `internal/agent` proves the integration against a fake OpenAI-compatible
  endpoint (text, multi-turn, tool, PublicError, cancel, session deletion
  and trace tests) plus a go.mod pin test. The opt-in live-provider smoke
  (`TestLiveProviderSmoke`, `LOREFRAME_LIVE_SMOKE=1` with `LLM_API_KEY` and
  `LLM_MODEL`) is not part of the deterministic local suite and was not run
  here (no live key).
- SQLite uses [`modernc.org/sqlite` v1.64.0](https://pkg.go.dev/modernc.org/sqlite@v1.64.0),
  a pure-Go driver. It was chosen over `mattn/go-sqlite3` (CGO) because the
  single deployable service should build as a static binary without a C
  toolchain on every machine, and the single-user loopback workload does not
  need CGO throughput. The driver sits behind `database/sql`, so swapping it
  later is a one-line import change plus `go.mod`; revisit only if profiling
  shows SQLite as a bottleneck.
