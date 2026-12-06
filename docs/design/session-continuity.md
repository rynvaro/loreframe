# T17 — Optional session continuity design scope

Status: proposed, not an accepted change to D7. Tracking issue [#66](https://github.com/rynvaro/loreframe/issues/66). Reassess after T15.7 #65. T14 may proceed without this extension; implementation requires a separate reviewed design.

## Current behavior and motivation

D7 persists works, revisions and proposals in SQLite; active Axiom history and player state/events are process-local. Leaving/closing a session releases it; fresh entry/reload is read-only and explicit Start creates a new session. Creator reopening creates a fresh conversation. Same-session page navigation retains dialogue/state. The maintainer observed real dialogue succeeds but reopening play starts over. Cross-exit restoration is not a core assessment requirement, but is useful for continuous creation and play. Do not label an unsupported operation Continue.

## Candidate slices

### T17.1 — Creator history and continuation

Per-work durable conversation identity, displayed committed messages and proposal links/status; reopen without automatically sending a message or applying a proposal. Distinguish an audit transcript from canonical model context: transcript-only does not imply the model remembers. Inspect pinned Axiom Store history/import/export and lifecycle contracts before choosing ownership. Prefer one canonical durable history authority or an explicitly derived read model, never two independently writable histories. Resume against the current saved head with fresh resource reads and current approval guards; preserve complete tool-call/result groups when restoring model history; never replay old tool calls or approvals. Clarify limits, truncation policy and explicit new conversation/delete semantics.

### T17.2 — Player save and continue

Separate durable save identity from active runtime/agent session identity. A saved checkpoint must bind work/revision, current page, state sequence, typed values, committed events, canonical dialogue history and their ordering. Restore only coherent committed state, not a partially admitted turn. Define atomic checkpoint authority and crash/reconciliation behavior at the boundaries of SQLite and Axiom; no duplicate committed feedback or replies, no reexecution of uncertain model or action requests. Explicit Continue resumes pinned revision, Restart creates a new experience, Return preserves completed checkpoint, Delete is explicit. Do not silently move a saved game to a new revision. Direct URL/reload does not create/resume until explicit user action. Keep isolation and bounded retention, define failure/cancellation/expiry/cleanup and migration behavior.

## Required design decisions before implementation

Inspect actual Axiom Store contracts and current lifecycle, compare transcript-only and canonical-history restoration, choose ownership and checkpoint/transaction strategy; specify schema, APIs, migration, retention, redaction, failure semantics, and revised D1/D4/D6/D7 acceptance. Test restart and interruption at each commit boundary, exact request identity, concurrent attempts, revision pinning, no hidden data loss, deletion and resume failure. No general durable in-flight Run restoration, distributed storage or auth. Create T17.1/T17.2 implementation issues only after this decision is reviewed. Until then preserve existing D7 behavior and its truthful UI.
