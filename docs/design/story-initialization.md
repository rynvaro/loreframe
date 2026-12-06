# D9 extension — AI-assisted story initialization

Status: proposed for review; implementation in T15.5 / #63 after #62 and #68. This is an entry-flow extension, not a replacement of the approved AI Create and contextual-editor concepts. The original two SVGs remain unchanged.

![Story initialization concept](../assets/studio-story-initialization.svg)

The SVG is an English schematic, not a screenshot or actual model response.

## 1. Product journey

My stories → New story → AI-assisted creation (default) or Manual creation → review/edit initial fields → explicit Create story → existing saved-work Studio in AI Create mode.

The AI entry asks for a natural-language brief and offers a sample prompt that fills the input without submitting it. Generate draft is explicit; generation shows an honest pending/error state, not synthetic progress. Return a suggested title, first character name/persona, opening and optionally a catalog avatar; the user can edit all fields or regenerate deliberately. Manual entry remains available without a model, and uses the same review form and confirmation. Cancel before confirmation leaves no work or revision. Switching modes preserves editable values or asks before discarding; it must not implicitly start a Run.

The first work is deliberately chat-only and playable. Additional characters, pages, worldbook and actions are composed in the existing work-scoped Creator after creation. No requirement for a blank invalid work, provisional revision, auto-generated artwork or new game primitives.

## 2. Reuse the existing creation contract

D7's POST /api/works accepts requestId, title, character (name, persona, optional avatarCatalogId) and opening; the WorkService generates IDs and the initial chat page and atomically persists work + initial revision. This remains the only write authority. Factor/reuse the existing initial-work normalization, candidate assembly and validation so preflight checks and final creation use one domain contract. Preview fields are not persisted, and no fake work/revision IDs are exposed. On confirmation revalidate using the live catalog and normal creation service; neither model output nor a draft grants authority. No change to the existing creation wire shape, revision provenance, work schema or proposal/apply protocol.

## 3. Separate bounded initialization capability

Introduce a narrow same-origin POST /api/story-drafts (proposed logical wire contract: {requestId,brief}; success {runRef,runStatus,draft:{title,character:{name,persona,optional avatarCatalogId},opening}}; use D7 error envelope). Publish exact DTO fixtures and bounds during #63 before wiring UI. This is a non-persisting AI suggestion, not a durable Work or Proposal. Reuse configured OpenAI-compatible adapter, Axiom Runtime/Store and existing limits/terminal checks. The host starts a fresh isolated initialization Run with host-generated identity and no work ID, existing-work Creator history or tools. A single narrowly scoped stage_story_draft tool accepts the initial fields without requestId or any creation authority. Its executor uses the shared creation validation, holds only invocation-local candidate data, and returns a bounded candidate identity/diagnostic. For optional avatar selection, supply only bounded actual approved avatar choices with verified catalog IDs; omission is valid; invalid/unavailable IDs must not silently become approved. No other catalog mutation, arbitrary path/URL, generate_asset, propose_changes, or existing-work read/write tool.

Use the same last-attempt and terminal-publication principles as D6: a later rejected tool call invalidates an earlier staged candidate even if the executor was never invoked. Return a draft only after a completed, reconciled Run and a matching successful last stage_story_draft result. On failure, cancellation, mismatch, or uncertain outcome return an honest typed error and never create a work. Do not parse prose as trusted structured output or add an application Agent Loop. Reuse admission/capacity and bounded cancellation/reconciliation/cleanup facilities; a new ephemeral session must not leak across repeated requests. No change to the Axiom dependency or global step budget.

## 4. Admission, retries and UI lifetime

Generation is explicitly admitted and bounded by the server's existing local capacity policy. Freeze requestId + exact brief for a generation attempt; coalesce/fence concurrent identical in-flight requests and reject conflicting reuse in the retained scope. Retain bounded process-local terminal outcomes under the existing admission pattern; replay only a retained exact outcome. No durable draft or generation retry guarantee across restart, and no claim of exactly-once provider billing. An unknown result must never trigger an automatic new generation; resolve retained outcome or explicitly abandon it before a deliberate new attempt. A late result must not replace newer input, manual fields or a departed view. Use cancellation/drain and cleanup; keep the pending/uncertain guard until safe, and do not let theme/locale/navigation trigger a paid Run. This is not T17 session continuity.

On explicit confirmation freeze the exact edited create payload and a separate creation requestId. Use existing D7 durable creation replay on an ambiguous HTTP result; identical retry returns original work/revision and changed payload with the same ID conflicts. Do not discard/change the frozen payload or auto-submit a new ID while creation is uncertain. On confirmed success navigate to the authoritative saved work, then use existing Studio entry and session ownership; never create a play session automatically. Manual creation remains functional with missing/unavailable model configuration. Keep input bounded, localized errors actionable, and provider diagnostics credential-safe.

## 5. Scope and acceptance

- #63 owns the narrow draft-only backend contract, initial-work review UI, shared visual system and existing AI/manual workspace handoff. This is an explicit limited exception to its prior no-new-backend-contract wording; all other #63 boundaries stand. #68 remains a prerequisite and no task ordering changes.
- #65 rehearses both paths using the actual app, including a real configured provider for AI initialization, actual saved chat-only work and normal dialogue before scene composition. Capture actual desktop/phone views in both locales/themes; keep fixture and real-provider evidence distinct.
- Verify malformed/oversized/unknown fields, invalid avatar, model unavailable, cancellation, failed last attempt after success, uncertain outcome, late result, duplicate/conflicting generation, bounded cleanup, editable draft, explicit regeneration and manual fallback. No work/revision/proposal writes before confirmation, and no hidden calls on mount, mode switch, locale or theme change.
- Verify create replay after lost response (including restart), conflicting payload, one initial revision and correct entry page, no implicit play, and existing departure/controller guards. Reuse existing D7 tests and add focused backend/adapter, UI and actual browser tests at the final head.
- No new task, general bootstrap engine, structured-output provider dependency, durable generation database, automatic asset generation, blank persisted work, or change to #62/#68/#64. The current #62 live proof can use manual initialization; the improved entry is not required to close that gate.
