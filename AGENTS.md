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
- Store manually laid-out SVG diagrams under docs/assets/diagrams/ and reference them with relative Markdown image links. Use English labels, explicit colors, readable text, and routed connectors. Avoid Mermaid rendering dependencies and external resources in SVGs.
- Do not commit credentials, private assessment materials, or generated build artifacts.
