<div align="center">
  <img src="docs/assets/logo.svg" alt="Loreframe logo" width="120" />

  <h1>Loreframe</h1>

  <p><strong>An AI-native interactive storytelling engine.</strong></p>
  <p>Imagine worlds. Shape stories. Play possibilities.</p>
</div>

> **Status:** Playable product with a Creator Studio, Player, revision history, AI proposals and scoped asset library. The implementation baseline includes the standalone release build ([#112](https://github.com/rynvaro/loreframe/pull/112)); final integrated acceptance ([#65](https://github.com/rynvaro/loreframe/issues/65), [#45](https://github.com/rynvaro/loreframe/issues/45), [#23](https://github.com/rynvaro/loreframe/issues/23)) remains open. See the [roadmap](docs/roadmap.md).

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

Loreframe builds on [Axiom](https://github.com/rynvaro/axiom), an independently maintained, embeddable agent execution kernel.

Axiom handles generic model and tool execution. Loreframe owns storytelling-specific data, editing policy, scene rendering, and player state. The two projects evolve independently.

## Implementation status

- T01–T13 and T16: core backend, editor/player, API and frontend boundaries implemented.
- Product shell, bilingual UI and immersive player: [#59–#61](https://github.com/rynvaro/loreframe/issues/45), [#86](https://github.com/rynvaro/loreframe/pull/86).
- Early real-provider scene rehearsal and mobile interaction: [#62](https://github.com/rynvaro/loreframe/issues/62), [#81](https://github.com/rynvaro/loreframe/pull/81).
- Scoped asset library: upload, search, explicit sharing, confirmed SVG generation and grounded asset choices ([#68](https://github.com/rynvaro/loreframe/issues/68), [#87–#91](https://github.com/rynvaro/loreframe/issues/68), [#104](https://github.com/rynvaro/loreframe/pull/104), [#105](https://github.com/rynvaro/loreframe/pull/105), [#111](https://github.com/rynvaro/loreframe/pull/111)).
- AI-first Studio, contextual editors, candidate preview and version navigation ([#93](https://github.com/rynvaro/loreframe/pull/93), [#94](https://github.com/rynvaro/loreframe/pull/94), [#103](https://github.com/rynvaro/loreframe/pull/103)); [#63](https://github.com/rynvaro/loreframe/issues/63) remains open for its complete acceptance.
- Durable story drafts, optional initial worldbook, guided scene/chat editing and live Creator activity ([#75](https://github.com/rynvaro/loreframe/issues/75), [#64](https://github.com/rynvaro/loreframe/issues/64), [#106](https://github.com/rynvaro/loreframe/pull/106), [#107](https://github.com/rynvaro/loreframe/pull/107)).
- Standalone embedded release build: [#112](https://github.com/rynvaro/loreframe/pull/112).

Merged implementation is distinct from full product acceptance. Historical test evidence, remaining checks and deferred session continuity are tracked in the [roadmap](docs/roadmap.md). The [architecture and evaluation guide](docs/evaluation-guide.md) summarizes the current system, approval flow and extension example.

## Design documents

- [Architecture and evaluation guide](docs/evaluation-guide.md)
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
make release           # standalone binary at dist/loreframe
```

For deployment, `make release` embeds the frontend and bundled assets into a
standalone executable at `dist/loreframe`. SQLite data and model credentials
remain external. See the [standalone deployment guide](docs/design/standalone-deployment.md)
for configuration and verification.

### Configure a model for AI features

`make run-app` also works without a model: you can browse saved stories, use
deterministic interactions, and edit manually. AI story setup, the Creator
assistant, character replies, and AI SVG generation require a configured
provider. A successful startup or `/healthz` check does not verify model access.

| Environment variable | What to set |
| --- | --- |
| `LLM_BASE_URL` | Base URL of an OpenAI-compatible Chat Completions API, without `/chat/completions`. Defaults to `https://api.openai.com/v1`. |
| `LLM_MODEL` | Exact model ID from the provider. Leave empty for model-free mode. Choose a model that supports tool calling for AI creation. |
| `LLM_API_KEY` | API key for that provider. Leave empty only in model-free mode or for an endpoint that does not require authentication. |

For example, to use [DeepSeek](https://api-docs.deepseek.com/), set these
variables in the shell that starts Loreframe:

```sh
export LLM_BASE_URL='https://api.deepseek.com'
export LLM_MODEL='deepseek-flash'
export LLM_API_KEY='replace-with-your-own-api-key'
make run-app
```

For an already built standalone release, use the same three environment
variables and replace `make run-app` with `./dist/loreframe` (or the path to
the copied executable). After starting, send a message in a story's Creator
Studio to verify the model connection. Restart Loreframe after changing the
settings.

The server reads only its process environment, not a `.env` file. For a
source checkout, you can copy [`.env.example`](.env.example) to `.env`, edit
the values, then run `set -a; . ./.env; set +a` before `make run-app`.
Keep the API key server-side and out of Git. For the standalone release, leave
the catalog and web directory overrides unset unless you want to replace the
embedded files.

Verification: run `make test`, `make vet`, `make lint`, `make web-build`
and `CGO_ENABLED=0 go test -tags loreframe_embed ./...` for the standalone
build. See the [evaluation guide](docs/evaluation-guide.md#running-and-verifying)
for interactive checks.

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
dimensions and anchors, plus the scoped managed asset library described in
[the asset design](docs/design/asset-library.md).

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

The executable loads the approved catalog, migrates SQLite, composes the application services and serves the built frontend from the same loopback origin (filesystem or embedded release). The frontend provides the player gallery, Creator Studio and saved-work player. `/healthz` remains available. With no configured `LLM_MODEL`, backend work/action operations remain available without model calls; AI creator and character dialogue operations require a configured model. Keep API keys server-side.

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

## License

Loreframe is publicly viewable source under the limited [Loreframe Evaluation License](LICENSE), not an OSI-approved open-source license. Individuals and organizations may obtain, inspect, build and run the project locally for private technical evaluation, including internal hiring assessment. Production use, integration into other products or services, commercial exploitation beyond the permitted evaluation, public deployment and redistribution require separate permission, subject to applicable law, GitHub terms and third-party licenses.
