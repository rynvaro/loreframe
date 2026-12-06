# Initial worldbook for story drafts

Status: proposed extension to the [story initialization design](story-initialization.md)
for #75. No change to the manual persistence scope in #96.

## Experience

Story setup should establish both what the player sees first and what the story
should remember later. The opening is player-visible. Initial worldbook entries
are author-authored reference material for matching gameplay turns; they do not
appear in the opening, and they are not a secrecy mechanism.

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
triggers the player is likely to type. Do not generate additional characters,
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
  accept newly staged entries. When on, allow zero to three complete suggestions
  grounded in the brief; do not invent a setting merely to fill a quota.
- When opt-in is on and a draft already contains entries, explain that the
  generated set replaces those entries in the draft and require explicit
  confirmation before Generate. Show the resulting rows in the editable review
  and allow the author to remove or change them before Create story. An invalid,
  stale, cancelled or failed result must not overwrite saved manual entries.
  The existing result replay and revision fence also cover the worldbook option
  and content. GET and switching mode do not trigger generation.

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

- Save partial manual entries, restart, reopen, edit and remove them. Empty
  initialization behaves as before. Unknown fields, invalid bounds and a
  partially filled row on confirm produce specific errors.
- Toggle the generation option explicitly. Off preserves manual entries; on
  yields editable, bounded suggestions from the same Run after the appropriate
  replacement confirmation. Stale/cancelled/invalid output never changes the
  saved list. Conflicting same-ID reuse is rejected.
- Confirm and replay across restart: one Work and one first revision, with
  the exact reviewed entries. The existing Studio Worldbook editor shows those
  entries. A scripted player turn with a matching keyword uses the entry;
  a nonmatching turn and the visible opening do not. No implicit play.
- Verify desktop/mobile, both locales/themes and keyword entry under a Chinese
  IME. Keep actual configured-provider evidence separate from scripted tests.
