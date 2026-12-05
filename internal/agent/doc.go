// Package agent is the Loreframe composition of the Axiom execution
// kernel: provider configuration, per-Run Kernel construction, the
// ContextModel wrapper, bounded HTTP trace transport and shared
// session lifecycle.
//
// Axiom owns generic Run execution, canonical active-session history,
// tool coordination, limits, events and usage. Loreframe owns the
// provider configuration, the per-Run model wrapper, session admission
// policy and the interpretation of terminal outcomes. No application
// Agent Loop, provider-specific SDK calls or new Kernel abstraction
// live here; the package composes the public Axiom ports only.
//
// Composition rules (docs/design/ai-integration.md):
//
//   - One application-level built-in Axiom memory Store is shared by
//     all Runs. A fresh Kernel is constructed per Run and binds the
//     invocation-specific ContextModel, the registry and the shared
//     Store at construction; bindings are never swapped on a live
//     Kernel.
//   - Character Runs use a non-nil empty registry and AllowedTools=[].
//     Creator Runs receive scoped executors (T08); this task only
//     proves the composition with representative tools.
//   - Both agents explicitly choose FailureHistoryIsolate. Retain is
//     not a product feature; the notice-preservation path is verified
//     only by a compatibility test.
//   - Wait is authoritative. Cancelling the Wait context never cancels
//     the Run. Session cleanup goes through the optional
//     store.SessionDeleter on idle sessions only.
package agent
