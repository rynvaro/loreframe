# Contributor guidance

These rules apply to all human and AI contributions across the Loreframe repository.

## Language

- Write all project documentation, source-code comments (including doc comments), diagram labels, commit messages, issue descriptions, pull request descriptions, and review comments in English.
- Maintain one English documentation set. Do not add translated or bilingual copies of project documentation.
- This is a repository contribution convention, not a restriction on authored story content, player input, dialogue, or future UI localization.

## Design and changes

- Prefer designs that remove complexity. Keep Axiom-independent business policy in Loreframe; request Kernel changes only for demonstrated generic gaps.
- Keep proposed design separate from implemented behavior. Update affected documents with contract changes.
- Use small focused issues and pull requests. Do not merge a design or implementation without maintainer review.
- Before implementing a task, read [the implementation plan](docs/design/implementation-plan.md), its recommended engineering directory and the relevant D1–D7 contracts. Respect package ownership and dependencies; create directories only when implementing their responsibilities. File names and internal decomposition remain flexible. Do not introduce empty packages or speculative abstractions.
- Link the issue's actual prerequisites and applicable acceptance checks. Normal implementation does not require a new proposal; review material changes to accepted contracts.
- Store manually laid-out SVG diagrams under docs/assets/diagrams/ and reference them with relative Markdown image links. Use English labels, explicit colors, readable text, and routed connectors. Avoid Mermaid rendering dependencies and external resources in SVGs.
- Verify changes locally using the applicable Makefile targets and record actual commands, results and untested paths in each PR. Do not add or depend on GitHub Actions, hosted CI workflows or required Actions status checks. Paid-provider tests are explicit opt-in checks, separate from the deterministic local verification suite.
- Do not commit credentials, private assessment materials, or generated build artifacts.

## Parallel development and documentation

- Keep implementation pull requests focused on code, tests, and task-specific contracts.
- Do not update shared README files, roadmap progress, or implementation status as part of an individual implementation task.
- Consolidate shared documentation and progress updates into separate documentation pull requests based on merged implementations.
- Record implementation details, actual verification results, and outstanding checks in the implementation pull request description.
- Keep accepted design contracts unchanged unless a concrete implementation issue requires a coordinated contract change. Review necessary contract changes before dependent implementations proceed; keep affected contract documentation and implementation consistent.
- Include task-specific interface contracts and verification fixtures in the implementation pull request when downstream tasks depend on them.
- Avoid modifying shared files outside the task's ownership boundary without coordination.
