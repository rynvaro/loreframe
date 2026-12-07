# Creator run activity

AI Create has a collapsed **Run activity** control. Opening or closing it only
changes the presentation. It shows a chronological timeline for the current
turn, including model phases, tool start/success/failure, and the host outcome.
If observation ends without a confirmed result, the panel marks the timeline
as incomplete without changing the request outcome.
Chat text, approval, proposal application, and exact-request recovery keep
their existing POST behavior. A timeline cannot apply or retry a proposal.

The browser observes the same request ID over
`GET /api/creator-sessions/{sessionId}/activity?requestId={requestId}` using
Server-Sent Events. Each `activity` frame contains a sequence, a fixed event kind
and, for known Creator tools only, a tool name. Reconnection uses
`Last-Event-ID`; the cursor is scoped to that session and request. A stream
without a cursor can connect before the run starts. Once the reader has
observed its turn, replacement by another turn ends that subscription without
emitting any of the replacement turn's events. An open stream gets an
`activity-end` signal when the observation ends, while an already consumed or
superseded cursor receives HTTP 204 on reconnect. Only the latest admitted
turn is retained per live session; nothing is stored in SQLite. The live buffer and
stream count and lifetime are bounded. Observation neither admits a run nor
holds the session gate. Closing the observer does not cancel the POST or run.

Loreframe consumes the existing Axiom run events independently of network
observers. Only a host-reconciled, saved proposal is labeled as saved. Kernel
terminal events alone do not establish application outcomes. If the original
POST returns an unavailable outcome, the timeline records that uncertainty,
not a terminal result. Later same-request reconciliation can append the
confirmed outcome to the same timeline without starting another run. The normal
POST is still the authority for chat and proposal cards. The stream never
includes prompts, model text, reasoning, tool arguments/results, raw error
messages or resource identifiers. An interrupted or incomplete feed is not a
failed creator request.

## Local step diagnostics

Set `LOREFRAME_CREATOR_DIAGNOSTICS=1` when starting the server. After the host
reconciles a run, the existing `CREATOR_DIAG` summary is followed by bounded
`CREATOR_DIAG_STEP` rows keyed by run ID and step ordinal. The local log and
the live Studio panel are separate. Neither admits or changes an invocation.

Rows report elapsed milliseconds (or `unknown`), tool/model outcomes, and
allowlisted rejection categories. Model rows count tool calls and text bytes,
not provider tokens. Lookup rows show resource kinds or search controls and
returned counts where available. `repeat_of` points to the first matching
lookup or identical proposal arguments in the same run. Search comparison
includes filters, effective limit and cursor, so a different page is not a
repeat. `query_ref` groups equal trimmed nonempty search queries even if their
filters differ. These are conservative in-memory comparisons; search terms are omitted
by default. No tool call is suppressed by these diagnostics.

When troubleshooting the exact keyword, set
`LOREFRAME_CREATOR_DIAGNOSTICS_QUERY=1` **along with** the existing diagnostics
flag. Only local `search_assets` step rows then include the requested `q`
after the tool's whitespace trimming, before library normalization. The log
quotes/escapes the value on one line and bounds it to 192 UTF-8 bytes.
A failed step can still show its requested query; that does not mean it
searched the catalog. Treat these opt-in lines as potentially private.
Facet values, other tool arguments, result bodies, model text, credentials,
and comparison hashes are still excluded. The compact summary and Studio
activity stream never show the query.
