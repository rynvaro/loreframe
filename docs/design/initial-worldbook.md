# Initial worldbook for story drafts

Status: proposed extension to the [story initialization design](story-initialization.md)
for #75. No change to the manual persistence scope in #96.

## Experience

Story setup should establish both what the player sees first and what the story
should remember later. The opening is player-visible. Initial worldbook entries
are author-authored reference material for matching gameplay turns. They are
not rendered as opening text and are not a secrecy mechanism. Put facts the character
must always know in persona or other persistent story context. A nonmatch
prevents this turn's matcher from adding the entry, but does not remove facts
already in the conversation.

    New / resume story
      Idea     [AI-assisted | Manual]
      [ ] Suggest initial worldbook entries   (AI-assisted only)
      [Generate / cancel]
      Title · first character · optional avatar · opening
      Initial worldbook (optional)   0–3 entries
        Entry 1   [Trigger words]   [Setting text]   [Remove]
        [Add entry]
      [Save draft]   [Discard]   [Create story]

The optional section sits below Opening in both modes. Collapse it when empty
on small screens, with an explicit Add entry action. Expand it when generated
entries appear or any row needs attention. Use the existing tokens, inputs,
focus patterns and localization. Use individual keyword tokens and plain text
rather than a comma-only input; Enter must not commit an unfinished IME
composition. Do not require setup of an empty worldbook to create a story.

Use concrete setting facts, for example a trigger of “lighthouse” and text
saying that low tide reveals a hidden door beneath the lighthouse. Ask for
triggers the player is likely to type. Explain in the UI that the existing
matcher checks whether the current player message contains the literal keyword,
ignoring case; it does not perform semantic search or word-boundary matching.
Do not generate additional characters,
pages, variables, advanced conditions, or opening text derived from private
notes without review. No full worldbook editor in the creation flow; after
confirmation the existing Studio Worldbook editor owns all edits.

## Draft and generation contract

- Add optional `content.initialWorldbook`: an ordered list of up to three rows
  with `keywords: string[]` and `content: string`. Older saved drafts without
  the field read as empty. Reuse the draft content JSON and the existing
  lifecycle/version; no new worldbook aggregate or table. Draft IDs and row
  UI keys are not Work resource IDs. The full-replacement Save DTO accepts a
  missing field or an empty array as an empty worldbook, rejects null and
  unknown/duplicate fields, and continues to allow partial rows.
- Bound draft rows to five keyword slots each; use existing
  `work.MaxKeywordLength` and `work.MaxTextLength` byte limits and the draft's
  existing string safety rules. Keep partial input lossless within these
  bounds. A shared normalizer for generation and confirmation trims surrounding
  whitespace, ignores blank keyword slots, and deduplicates exact trimmed
  tokens while preserving the order and spelling of the first occurrence.
  A wholly blank row is ignored on confirmation; any other incomplete row is
  an actionable validation error, not silently dropped.
- Generate has an opt-in `includeInitialWorldbook` flag, off by default.
  Freeze it with the brief and expected version, and include it in the durable
  request fingerprint. Use the same isolated initialization Run and staging tool;
  no second model call. When off, preserve existing entries exactly and do not
  accept newly staged entries, even if the preserved manual rows are partial.
  Validate generated title/character/opening and optional avatar independently
  of those unchanged rows. A partial saved worldbook is actionable at Confirm,
  not a reason to reject valid generation with the option off. When on, allow
  zero to three complete suggestions
  grounded in the brief; do not invent a setting merely to fill a quota.
- When opt-in is on and a draft already contains entries, explain that the
  generated set replaces those entries in the draft and require explicit
  confirmation before Generate. Show the resulting rows in the editable review
  and allow the author to remove or change them before Create story. An invalid,
  stale, cancelled or failed result must not overwrite saved manual entries.
  The existing result replay and revision fence also cover the worldbook option
  and content. GET and switching mode do not trigger generation.

## Compatibility with manual draft receipts

Use one canonical encoder for draft equality, persistence and new operation
fingerprints. Missing and `[]` initial entries are the same value; omit
`initialWorldbook` entirely for that value. For empty entries, retain #96's
exact field order, JSON encoding and existing version/content fingerprint
wrapper. Do not add a schema tag or an explicit empty list to those bytes.
Do not apply Confirm's trimming or blank-row removal to Save or its
fingerprint: an authored partial row remains meaningful draft input. Preserve
row and keyword order, and copy mutable slices at ownership boundaries so later
edits cannot mutate a saved snapshot, a staged result or a replay receipt.
Compare canonical content explicitly rather than using Go struct equality.
An equal save preserves version, timestamp and list order.

Decode legacy content and exact replay receipts without rewriting stored
records or re-reading current draft fields into their responses. Old create,
save, discard and confirm IDs still replay their original successful result,
even after newer saves or conversion. An empty-field spelling change from
omitted to `[]` is not conflicting reuse; any different canonical payload or
expected version remains a conflict. No schema migration or receipt backfill is
required just to add the optional field.

## Encoded size and admission

- Limit canonical draft content to **96 KiB** after the actual UTF-8 JSON
  encoding (including escaping); the legacy #96 per-field maxima fit even
  under worst-case JSON escaping. Bound each complete retained operation
  receipt, including metadata and any suggestion, to **100 KiB**. A generation
  receipt must not duplicate both the full current draft and a full suggestion;
  store one bounded result and its version/IDs, and use the draft read endpoint
  for current content. Combined with #96's 2,048 receipt limit, this bounds the
  receipt JSON budget to 200 MiB, excluding database/index/WAL overhead.
  Keep the 128 draft limit and reserve one terminal receipt per active draft;
  durable generation operations must not consume those reservations.
- Limit the serialized staging call arguments to **16 KiB**, and use the lower
  of that cap and the Axiom/tool/adapter limits for the configured route. Use an
  explicit isolated output/token budget and bound the full provider input plus
  output reserve against its configured context limits. Before any paid attempt,
  check the exact frozen intent, brief, serialized prompt and output reserve,
  capacity, and allowed tool/options; do not pass unrelated manual rows to the
  provider when worldbook generation is off. Reject oversize or unsupported
  configurations with an actionable error and no model call. Do not assume byte
  counts equal token counts.
- Enforce actual tool argument and result size again on model return; validate
  staged fields and the opted-in complete rows, then separately check byte
  bounds on the merged content and exact persisted receipt before publication.
  If the model gives no valid output within budget, return a bounded failure and
  leave the saved draft untouched. Reject explicitly, never silently truncate
  fields, drop authored rows or discard successful replay records. The staged
  and retained payload limits sit below D7's 1 MiB HTTP request and 2 MiB
  response bounds; list/status must not inline unbounded histories.

## Conversion and runtime

Confirm reads the exact saved draft version. The host maps complete rows to
enabled entries under deterministic, path-safe IDs (for example
`initial_lore_1`) with no `when` condition, then runs the existing Work
validation and commits the Work, its first revision and the draft receipt
together. Return field errors mapped to the setup row, not a hidden internal
ID. Zero rows produces the same empty worldbook as before; the direct create
API remains unchanged.

A story with initial entries still starts with one Messages page and one
character. The normal player worldbook matcher decides whether to inject
an enabled entry based on the player's input; there is no unconditional
injection, separate retrieval path, new matcher, or Kernel change.

## Acceptance

- Open a database and replay receipts written by #96 before this field existed,
  including after a newer save or conversion. Check omitted versus empty Save,
  equal-save ordering and independent copies of ordered rows and keywords.
- Exercise aggregate encoded limits with escaped text and multibyte input, plus
  preflight rejection with no provider call and over-budget staged output with
  no publication. Verify generation does not spend terminal-reserved slots.
- Save partial manual entries, restart, reopen, edit and remove them. Empty
  initialization behaves as before. Unknown fields, invalid bounds and a
  partially filled row on confirm produce specific errors.
- Toggle the generation option explicitly. With the option off, preserve
  existing manual entries, including incomplete rows, while publishing valid
  generated base fields. Only confirmation reports an incomplete row. With the
  option on, return editable,
  bounded suggestions from the same Run after the appropriate
  replacement confirmation. Stale/cancelled/invalid output never changes the
  saved list. Conflicting same-ID reuse is rejected.
- Confirm and replay across restart: one Work and one first revision, with
  the exact reviewed entries. The existing Studio Worldbook editor shows those
  entries. A scripted player turn with a matching keyword uses the entry;
  a nonmatching fresh turn does not inject it, and the visible opening does not
  render it. Previously learned dialogue is not erased. No implicit play.
- Verify desktop/mobile, both locales/themes and keyword entry under a Chinese
  IME. Keep actual configured-provider evidence separate from scripted tests.
