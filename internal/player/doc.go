// Package player owns the play runtime: play session lifecycle,
// pinned revisions, the action executor with admission and
// idempotency, committed action events, the display-safe PageView
// projection and the character dialogue boundary.
//
// The package has no SQLite, HTTP or concrete model dependency. The
// work repository supplies immutable revisions through the narrow
// RevisionReader port (T04 implements it with SQLite); dialogue runs
// through the narrow DialogueService port (T07 wires the real Axiom
// integration). The work package owns the authored definition,
// strict decoding, validation and the shared condition evaluator;
// this package owns mutable gameplay facts only.
//
// The contract is defined by docs/design/player-runtime.md (D4),
// docs/design/renderer.md (D3), docs/domain-model.md (D2) and
// docs/design/persistence-api.md (D7). Actual Axiom terminal
// reconciliation belongs to T07/T10 and is not simulated here.
package player
