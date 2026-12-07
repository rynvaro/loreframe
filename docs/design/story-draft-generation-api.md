# Story draft generation and recovery API

This is the #75 backend contract for explicit AI generation. The browser
initialization flow consumes it in a later presentation change. The
[manual API](story-draft-manual-api.md) and
[initial worldbook design](initial-worldbook.md) still apply.

| Method and path | Request | Success |
| --- | --- | --- |
| POST /api/story-drafts/{draftId}/generations | `{"requestId":"gen-1","expectedVersion":2,"brief":"A seaside story","includeInitialWorldbook":true}` | 200 terminal outcome, or 202 if the exact operation is still pending |
| GET /api/story-drafts/{draftId}/generations/{requestId} | No body | 200 outcome without invoking the model |
| POST /api/story-drafts/{draftId}/generations/{requestId}/cancel | No body | 200 cancelled or the terminal outcome that already won |

The request is strict JSON; `includeInitialWorldbook` and
`resumeInterrupted` are optional booleans, off by default. Save the exact
brief before Generate; the expected version and brief must match the saved
draft for a new attempt. An accepted generation is one isolated Run, which
can use more than one model invocation to stage and finish its result. The
option does not start a second Run. It controls only the starter rows.
An opt-in generation replaces existing starter rows with the reviewed
suggestions; the caller must obtain replacement confirmation before submitting
this option for a draft with entries. An opt-out generation never passes
manual rows to the model or replaces them, including incomplete rows.

Outcomes include `draftId`, `requestId`, `status`, `expectedVersion`,
`includeInitialWorldbook`, and optional `runRef`, `publishedVersion`,
`suggestion`, `errorCode`, `resumeIntent`, and `interrupted`.
The durable pending receipt exposes `resumeIntent` with the exact saved
brief, expected version and requested worldbook flag. The brief is bounded
by the existing 4,096-byte limit; it is omitted from terminal receipts.
The flag remains on all terminal outcomes, so an opted-in empty suggestion
is distinguishable from opt-out. The response to an interrupted request
that returns a pending operation after stopping its local attempt reports
`interrupted: true`, the same as a later read. Status values are `pending`, `succeeded`, `stale`, `failed`,
and `cancelled`. Only a succeeded result publishes the versioned content.
A stale outcome has a separately inspectable generator suggestion and does
not publish. Result content contains the generated fields only, not a copy of
a newer draft. Read the draft again for authoritative current fields. Draft
GET may include `latestGenerationRequestId` as a recovery hint. It is not a
snapshot of the generation operation; obtain status separately.

A normal replay with the same ID and intent never calls the model again.
Changed intent under that ID is 409 `idempotency_conflict`. After an interrupted
pending operation, explicitly POST the returned `resumeIntent` fields
together with the generation's `requestId` and `resumeInterrupted: true`
to acquire a new attempt fence. A fresh client can discover the generation
with draft GET and read the exact intent from its status; do not reconstruct
it from the current editable draft. The resume flag is
not part of intent identity. If the stored version has changed, resume
conflicts; cancel the old operation and submit a fresh intent if desired.
The local service has one generation owner per database; do not run two
independent servers against the same database. The in-memory Run itself is
not recovered, and a lost uncommitted response may require a new paid call.

A fresh different ID cannot displace a pending operation (409
`draft_generation_busy`). Missing operation is 404
`draft_generation_not_found`. Offline fresh generation returns 503
`draft_model_unavailable` without storing an intent; existing durable reads,
cancel and replay still work. Failed model results use bounded safe codes
(`model_failed`, `invalid_suggestion`, or `context_too_large`) and leave the saved draft unchanged.
The authorized local Host/origin and no-store rules are the same as manual
drafts. Neither operation nor recovery creates a Work or starts Play.

Migration 006 adds durable generation records under the same global 2,048
operation capacity. Generation cannot spend a draft's reserved finalization
slot. At most one pending generation per draft is stored. Commit of the
generation result and any saved-draft change is atomic; successful discard,
conversion or cancellation fences it. No cleanup or receipt eviction.

The initialization adapter admits at most 16 KiB in one stage call, bounds
local stream output, and sends `max_tokens: 4096` on each compatible provider
request. Set `LOREFRAME_STORY_INIT_CONTEXT_TOKENS` to the configured model's
available context budget if it is below the host default of 32,768. This is
a host setting, not remote discovery of model capabilities. A conservative
serialized-byte allowance and token reserve are checked before tool use and
again against the actual HTTP body; this is not tokenizer parity. The existing
96 KiB content and 100 KiB retained-receipt limits also apply. Oversize
preflight fails before durable admission or a provider call; if the final
wire encoding still exceeds the bound, the oversized request is never
sent and the outcome is `context_too_large`. Shorten the brief or check
the configured model budget before starting a new attempt. An oversized
model response cannot publish. Provider traces are not captured for initialization Runs.

The initializer writes a short first spoken turn, not background exposition. The generated opening must be one line with one or two short sentences, up to 120 Unicode characters including spaces and punctuation. The tool checks common Chinese and English sentence punctuation and rejects overlong output for correction instead of truncating it. Manual openings retain the existing limits. Generated worldbook keywords use one literal phrase per array item. The initializer can split explicit list separators in a generated item and remove case-insensitive duplicates before validating the existing five-keyword limit. Internal spaces and Chinese phrases are preserved. This does not migrate or rewrite saved manual keywords.
