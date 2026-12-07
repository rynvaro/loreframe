# Explicit SVG generation slice of #68

Generate SVG is available in the global Shared and selected Story collections in Assets. Review shows the brief, canvas, destination and accepted object names before a separate confirmation. The form strips one sentence-ending period from the pasted object-name list, rejects punctuation inside a name, and points to the invalid field before issuing any request. A Story request may optionally correlate with a live owning Creator session, checked again at publication; manual generation and global Shared generation need none. This slice does not mount generation or picker controls in the old Studio. Existing ordinary Creator turns cannot call the drawing tool.

## Brief-first form

The only input needed to reach review is a nonblank brief. The form suggests an editable title and a 640 × 400 background, with no object marks by default. Explicit portrait/square/ratio cues or labeled pixel dimensions can select a canvas size. A named-object line can opt in to marks; ordinary scene descriptions do not. Suggestions run locally, retain the exact brief, and never invoke the provider. Advanced settings include the title, role, dimensions, metadata, and marks; explicit edits take precedence over suggestions. Confirming the reviewed settings is the only action that starts generation. No additional model pass or storage contract is added.

## Drawing grammar and limits

The configured text model makes an isolated, record-free Axiom attempt with at most six steps and only the `generate_asset` tool. Success is an actual library registration, not a model claiming to have drawn something. The vector input is JSON, maximum 24 KiB: 1–20 unique named ordered groups and at most 80 shapes total, with a literal RGB hex color per shape. All geometry is finite, inside the canvas; sides are 1–1600 px.

- Rectangle: `[x, y, width, height]`.
- Ellipse: `[centerX, centerY, radiusX, radiusY]`.
- Line: `[x1, y1, x2, y2]`, fixed one-pixel stroke contained inside the canvas.
- Polygon: 3–16 pixel-coordinate pairs with nonzero area.

A requested object mark must identify a uniquely named group. Its normalized rectangle is the union of validated geometry in the group. Names and arbitrary model strings are not interpolated into the SVG. The host emits only fixed SVG syntax; no SVG/XML input, text, code, custom attributes or external resources. Generated SVG is immutable and served through the same sandboxed image URLs as catalog images. The drawing is independent of hotspots or actions.

## Recovery

Migration 004 extends the single upload/share operation namespace. Maximum two live generation attempts inside the shared model admission gate, three explicit attempts per operation, 1024 retained generation identities. Durable records never contain the brief, generated prompt or provider response. The brief/constraints fingerprint can detect a different retry. The exact encoded model request also has a 16 KiB limit; over-limit input is rejected before any attempt is recorded, with no truncation. SQLite commits publication, the immutable ID and quota accounting together. The server reconciles the durable state even after provider failure. Cancellation races publication: if cancellation wins a late tool call cannot publish; if publication wins the asset remains. No automatic model retries, background worker or deletion.

The submit response can report a bounded, attempt-local diagnostic when no asset was published. It contains no provider text, and a later status lookup does not persist or reconstruct it. Inactive status reports when the three-attempt budget is exhausted; status lookup and cancellation stay available, but the form no longer offers another retry. Temporary admission capacity, asset storage capacity, and operation history capacity are separate from that budget.

A status check that overlaps submission cannot declare it absent, and a retry refusal does not resolve a pending operation. The form keeps its exact request in the page across an uncertain response, shows its operation ID, and offers status, explicit retry or cancellation as appropriate. A reload does not launch a model call; an existing operation can be looked up or cancelled using its operation ID in the original collection. Exact retry requires retaining the original form/request. No paid-provider or art-quality claims are based on the deterministic fixture.

The isolated SVG Run allows up to 60 seconds per model invocation and 70 seconds in total, within a 75-second host attempt deadline. These are SVG-only limits; Creator chat and Player dialogue are unchanged.

Generation review freezes the optional `disableThinking: true` setting with the confirmed request and its retries. Leaving the checkbox checked keeps the provider default and the existing request identity. Unchecking sends DeepSeek's thinking-disabled option only on the official endpoint with `deepseek-flash` or `deepseek-v4-pro`. Unsupported configurations reject the option before admitting an attempt. Other model features are unchanged. While sending or after an active status receipt, the form displays an indeterminate spinner, not a completion estimate.

The Assets collection selector is separate from the collection-scoped Add Asset control. Only Shared and a selected Story collection offer Upload Image or Generate SVG with AI. The confirmation card places the original brief beside a summary of the destination, canvas, role, thinking choice and any requested marks. On narrow screens the brief appears above the summary. Submission keeps the same summary while surfacing activity and cancellation; recovery by ID does not try to reconstruct a lost brief.

## Local diagnostics

Start the application with `LOREFRAME_SVG_DIAGNOSTICS=1 make run-app`. Look for `SVG_DIAG_READY` and the listening address before running a paid model attempt. The Studio-specific `LOREFRAME_CREATOR_DIAGNOSTICS` switch does not enable this log. For each admitted SVG attempt the service writes one `SVG_DIAG` summary to its terminal after reconciliation. Match `operation` to the form's generation ID. Total time covers backend preflight through durable reconciliation, excluding browser/network round-trip outside the service. The summary includes preflight, admission, execution and reconciliation, plus an ordered `steps` sequence in `ordinal:phase:status:elapsed_ms` form. The sequence covers each model invocation and tool call; drawing validation and registration are subphases of the tool time, not additional time to add. Durations use milliseconds with sub-millisecond precision; an unfinished step shows `-`, and zero calls means a phase was not reached. Logs are off by default and do not include briefs, object names, SVG or tool payloads, provider messages, credentials, or work/session IDs. Replays and status reads do not call the model or add another attempt summary.

`model_output` lists model calls only, in `invocation:first_output_ms:output_tokens` form. First output measures from the start of the invocation to its first nonempty normalized text or tool-argument fragment. It includes network delay, provider queueing, and any work before visible output; it does not measure hidden reasoning separately. Output token counts come from provider-reported completion usage, not byte counts or estimates. A dash means the fragment was not observed, or completion usage was not reported; a reported zero remains zero.
