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
