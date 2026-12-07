# Story initialization UI implementation

This is the #75 new/resume presentation over the existing
[manual draft API](story-draft-manual-api.md),
[generation API](story-draft-generation-api.md), and
[initial worldbook contract](initial-worldbook.md).

- `/studio/new` opens the AI-assisted and manual setup form directly without a write. Saving progress, requesting AI help, or creating a story allocates the internal draft only if needed. My stories and the playable gallery list saved works only; earlier setup progress is accessible through a disclosure on the untouched creation form.
- Once allocated, the recovery address `/studio/new/resume/{draftId}` replaces the current history entry without discarding the mounted form or its frozen requests. If a guarded history traversal temporarily moves the browser away, the replacement waits for restoration of the exact owning entry. Reload and existing `/studio/drafts/{draftId}` links read the saved setup; `/studio/new/manual` remains a legacy compatibility link. Neither is an extra product step.
- The dedicated draft controller keeps one saved snapshot and editable buffer.
  Saves and terminal transitions use frozen request bytes. An uncertain
  response never silently creates a new request. A newer saved version is
  shown separately; the author decides whether to keep local edits or use the
  latest saved fields. Discard again requires explicit consent at the current
  version. Controlled or browser departure protects unsaved edits and held
  writes. No model call or mutation is caused by locale, theme or mode.
- Generate explicitly flushes edits before calling the backend. Replacing
  existing base fields or opted-in worldbook entries requires consent. The
  controller recovers the original request through read-only status and uses
  the server’s frozen intent only after explicit resume. On success it reads
  saved content rather than reconstructing it from the suggestion. A stale
  suggestion is reviewable and can be copied explicitly to the buffer.
- The shared avatar picker uses only System/Shared before the Work exists.
  Saving, creating, or requesting AI help commits pending trigger edits first, like Enter or Add. An unfinished IME composition or a list over five triggers blocks submission with field feedback. Existing literal keywords remain unchanged unless their slot is edited. The initial worldbook accepts up to three editable rows, with keyword
  entry that does not commit an unfinished IME composition. The editor
  never injects lore into the opening. Confirm explicitly creates the Work,
  then opens Studio, not Play. Cancelling or leaving generation is not
  equivalent to deleting a draft.

## Acceptance rehearsal

1. Open New story, confirm no write on entry, save partial progress, leave, and resume from the creation form. Verify the saved work list excludes unfinished setup and that reload is read-only in both locales and themes.
2. With configured DeepSeek, explicitly generate with starter suggestions on,
   then edit the title and a trigger. Try a second run with the option off and
   make sure the saved entries remain. Confirm the resulting replacement
   message where applicable. Try cancellation and verify saved fields survive.
3. Create story explicitly, verify the entry in Studio's Worldbook and that
   no player session was created. Enter saved Play, start a session, then
   send a matching trigger and a separate fresh non-matching turn; verify
   the existing matcher behavior without exposing the worldbook as opening
   text. Local scripted evidence is not a substitute for the configured
   provider run.

Generation recovery distinguishes two operations. After an admission refusal,
discover the currently pending generation by reading the draft and its
recovery reference. After an uncertain POST, reconcile only the exact frozen
request ID; another client's result cannot resolve it. The pending panel
shows the original brief and whether the original request would replace
starter worldbook entries. Cancelling generation does not resolve a lost
manual save, confirmation or discard. If cancellation finds a committed
result, the current draft must be read successfully before another write.
