# Manual StoryDraft API

This #75 slice is the manual persistence and conversion API. AI generation, its
operation recovery, and the Studio new/resume UI are not implemented here. The
[story initialization design](story-initialization.md) governs those follow-ups.

| Method and path | JSON request | Success |
| --- | --- | --- |
| POST /api/story-drafts | `{"requestId":"create-1"}` | 201; an empty active draft at version 1 |
| GET /api/story-drafts | No body | 200; `{"items":[...]}` of active summaries, most recently changed first, with draft ID as tie-breaker |
| GET /api/story-drafts/{draftId} | No body | 200; latest draft, including terminal lifecycle when applicable |
| PUT /api/story-drafts/{draftId} | `{"requestId":"save-1","expectedVersion":1,"content":{"title":"Seaside"}}` | 200; exact saved draft |
| POST /api/story-drafts/{draftId}/discard | `{"requestId":"discard-1","expectedVersion":2}` | 200; discarded draft |
| POST /api/story-drafts/{draftId}/confirm | `{"requestId":"confirm-1","expectedVersion":2}` | 200; converted draft with Work and initial Revision IDs |

The draft object contains `draftId`, `version`, `state`, `content`, `createdAt`,
and `updatedAt`; converted drafts also contain `workId` and `revisionId`.
Summaries contain only `draftId`, `title`, `version` and `updatedAt`.
The list never echoes briefs or character notes. Dates are UTC RFC 3339. There
is no new public-play route, and all responses are private and not cacheable.

Save is a full replacement of the draft's editable fields, not a patch. An
omitted field becomes empty; incomplete drafts are allowed. `content` itself
is required, and may be an empty object. The editable fields are `brief`,
`title`, `characterName`, `characterPersona`, `opening` and optional
`avatarCatalogId`. Limits are 4,096 UTF-8 bytes for brief, persona and opening,
and 128 bytes for title and name. The avatar must be an available System/Shared
image; a Story-private image is never available before Work creation. Confirm
revalidates references and uses the shared initial Work definition. IDs use the
existing path-safe grammar. The usual local Host and same-origin write guards
apply. Request field names are exact; unknown, duplicate and null fields are
rejected, including nested content fields.

Errors use the D7 envelope. Missing draft is 404 `draft_not_found`.
`draft_not_active` and `draft_version_conflict` are 409 and include
`error.context.currentVersion`. A changed request under the same operation
kind/scope/request ID returns 409 `idempotency_conflict`. Creation uses global
scope; other mutation IDs are scoped to their draft and operation kind. Never
automatically rebase a discard after a version conflict: re-read and obtain
explicit confirmation before making a new request with a fresh ID. An equal
save does not advance version or reorder drafts. An exact successful replay
returns the original response even after a lifecycle transition or restart.
A competing confirm ID after conversion receives `draft_not_active`; GET
recovers the already-converted Work and Revision IDs. Confirmation never
creates a proposal or starts Play.

SQLite migration 005 stores up to 128 draft records and 2,048 successful
manual operation receipts per database, including terminal drafts and their
replay records. One receipt slot is reserved for confirming or discarding each
active draft. A new create requires slots for both the create receipt and its
terminal transition. Each fresh save ID, including an equal save, needs one
ordinary slot. A fresh create or save that would exceed the available capacity
returns 503 `capacity_exceeded`; reads and exact successful replays are still
available. The user can still confirm a valid saved version or explicitly
discard any active draft, using its reserved slot in the same transaction.
A terminal transition consumes its reserved slot; it does not free space for
new drafts or saves. There is no silent eviction or terminal cleanup in this slice. Back up the
SQLite database with the normal SQLite backup method (or after clean shutdown),
not by copying a live database file without its WAL. Resetting to a new
database is not a retention or replay-preserving cleanup procedure.

## Initial worldbook in manual drafts

The [initial worldbook extension](initial-worldbook.md) adds the optional
`content.initialWorldbook` field to Save and the draft response. An omitted
field or `[]` is the same empty value and is omitted from saved responses,
including legacy replay receipts. Store partial rows without trimming their
text. Rows accept only `keywords` (up to five keyword strings) and `content`
(setting text), and a draft accepts up to three rows. Each keyword is at most
64 UTF-8 bytes and setting text is at most 4,096 UTF-8 bytes. Empty keyword
arrays may be omitted in partial-row responses. Example partial save body:

```json
{
  "requestId": "save-lore-1",
  "expectedVersion": 2,
  "content": {
    "title": "Seaside",
    "initialWorldbook": [{"content": "Low tide reveals a door beneath the lighthouse."}]
  }
}
```

Confirm ignores wholly blank rows, trims complete rows, and removes exact
duplicate trimmed keywords in input order. Nonblank incomplete rows return
400 `invalid_input` with a row field in the error details (for example
`content.initialWorldbook[0].keywords`). Valid rows are copied into enabled
entries in the initial Work revision; no condition is added and the opening
does not render setting text. The player's existing matcher handles later
turns. The normalized Work entries do not overwrite the saved draft receipt.

The encoded draft and receipt limits are 96 KiB and 100 KiB respectively.
No existing receipt is rewritten or truncated. These limits apply to the
manual persistence path; AI initialization and its staging and recovery
endpoints are not implemented here.
