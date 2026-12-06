// Shared client contract tests (D7 sections 6-7). The wire shapes
// are pinned to the canonical internal/httpapi/testdata envelopes
// the same way T11 pins the renderer fixtures: the test reads the
// real Go files, so the client is verified against the canonical
// contract, not a drifted copy. The frozen-retry tests prove the
// D7 section 4 rule: an uncertain retry resends the exact frozen
// body text, including raw numeric literals.

import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it, vi } from "vitest";
import {
  ApiError,
  freezeCreatePlaySession,
  freezeCreatorMessage,
  freezeJson,
  freezeProposalAction,
  freezeRaw,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
} from "./index";
import { serializeOperations, upsertVariableOp, rawNumber } from "../editor/operations";

const goTestdataPath = (name: string): string =>
  path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    "..",
    "..",
    "..",
    "internal",
    "httpapi",
    "testdata",
    name,
  );

function readEnvelope(name: string): unknown {
  return JSON.parse(readFileSync(goTestdataPath(name), "utf-8"));
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

interface RecordedCall {
  url: string;
  method: string;
  body: string | undefined;
}

function recordingFetch(
  impl: (call: RecordedCall, index: number) => Response | Promise<Response>,
) {
  const calls: RecordedCall[] = [];
  const fetchFn = vi.fn(async (url: string, init?: RequestInit) => {
    const call: RecordedCall = {
      url,
      method: init?.method ?? "GET",
      body: typeof init?.body === "string" ? init.body : undefined,
    };
    calls.push(call);
    return impl(call, calls.length - 1);
  });
  return { fetchFn, calls };
}

describe("canonical envelope contract", () => {
  it("decodes the session-success play message envelope", () => {
    const envelope = readEnvelope("session-success.json") as {
      reply: { text: string; runId: string };
      runId: string;
      replayed: boolean;
      stateSequence: number;
      traceRef: string;
    };
    expect(envelope.reply.text).toBe("Hello there.");
    expect(envelope.runId).toBe(envelope.reply.runId);
    expect(envelope.replayed).toBe(false);
    expect(envelope.stateSequence).toBe(0);
    expect(envelope.traceRef).toBeTruthy();
  });

  it("decodes real play message and feed fixtures through the shared facade", async () => {
    const receipt = readEnvelope("session-success.json");
    const feed = readEnvelope("session-feed.json");
    const { fetchFn, calls } = recordingFetch((call) =>
      jsonResponse(200, call.method === "POST" ? receipt : feed));
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    const frozen = freezeJson("POST", "/api/play-sessions/p%2F1/messages", "req_1", {
      requestId: "req_1", expectedStateSequence: 0, input: "hello",
    });
    await expect(client.sendPlayMessage(frozen)).resolves.toEqual(receipt);
    await expect(client.getPlayFeed("p/1", "offset+1/=")).resolves.toEqual(feed);
    expect(calls).toEqual([
      { url: "/api/play-sessions/p%2F1/messages", method: "POST",
        body: '{"requestId":"req_1","expectedStateSequence":0,"input":"hello"}' },
      { url: "/api/play-sessions/p%2F1/feed?cursor=offset%2B1%2F%3D", method: "GET", body: undefined },
    ]);
  });

  it("preserves the frozen action when a valid JSON receipt has the wrong identity", async () => {
    const frozen = freezeJson("POST", "/api/play-sessions/game/actions", "expected", {
      requestId: "expected", expectedStateSequence: 0, pageId: "start", elementId: "next",
    });
    const { fetchFn, calls } = recordingFetch((_call, index) => jsonResponse(200, {
      playSessionId: "game", requestId: index === 0 ? "wrong" : "expected", sequence: 1,
    }));
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await expect(client.activatePlay(frozen)).rejects.toBeInstanceOf(TransportError);
    await expect(client.activatePlay(frozen)).resolves.toMatchObject({ requestId: "expected" });
    expect(calls[0]).toEqual(calls[1]);
  });

  it("parses the session-error envelope into a typed ApiError", async () => {
    const body = readEnvelope("session-error.json");
    const { fetchFn } = recordingFetch(() => jsonResponse(422, body));
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    const frozen = freezeCreatorMessage("sess_1", "rev_1", "make it better");
    await expect(client.sendCreatorMessage("sess_1", frozen)).rejects.toMatchObject({
      status: 422,
    });
    try {
      await client.sendCreatorMessage("sess_1", frozen);
      expect.unreachable();
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError);
      const apiError = error as ApiError;
      // no_valid_candidate is a 422 with the completed Run in
      // context, not a 200 answer (final T10 handoff).
      expect(apiError.code).toBe("no_valid_candidate");
      expect(apiError.status).toBe(422);
      const context = apiError.context as {
        runRef: { runId: string; sessionId: string };
        runStatus: string;
      };
      expect(context.runStatus).toBe("completed");
      expect(context.runRef.runId).toBeTruthy();
      expect(context.runRef.sessionId).toBeTruthy();
    }
  });

  it("reads the session-feed contract: messageId carries chunks, omitted index means 0", () => {
    const feed = readEnvelope("session-feed.json") as {
      entries: {
        kind: string;
        runId?: string;
        messageId?: string;
        chunkIndex?: number;
        chunkTotal?: number;
      }[];
    };
    const messages = feed.entries.filter((e) => e.kind === "message");
    expect(messages).toHaveLength(2);
    for (const entry of messages) {
      expect(entry.messageId).toBeTruthy();
      // The first chunk omits chunkIndex, which means 0 (D7 section
      // 7 / final T10 handoff); RunID alone cannot tell the user and
      // assistant chunks of one turn apart.
      expect(entry.chunkIndex ?? 0).toBe(0);
      expect(entry.chunkTotal ?? 0).toBe(0);
    }
    expect(messages[0].runId).toBe(messages[1].runId);
  });

  it("pins the preview source identity contract", () => {
    const revision = readEnvelope("preview-revision.json") as {
      source: { kind: string; revisionId?: string };
      pageView: { revisionId?: string };
      chatInputDisabled: boolean;
    };
    expect(revision.source.kind).toBe("revision");
    expect(revision.source.revisionId).toBe(revision.pageView.revisionId);
    expect(revision.chatInputDisabled).toBe(true);

    const manual = readEnvelope("preview-manual.json") as {
      source: { kind: string; revisionId?: string; baseRevisionId?: string };
      pageView: { revisionId?: string };
    };
    expect(manual.source.kind).toBe("manual");
    expect(manual.source).not.toHaveProperty("revisionId");
    expect(manual.pageView).not.toHaveProperty("revisionId");
    expect(manual.source.baseRevisionId).toBeTruthy();

    const proposal = readEnvelope("preview-proposal.json") as {
      source: {
        kind: string;
        revisionId?: string;
        baseRevisionId?: string;
        proposalId?: string;
        proposalStatus?: string;
      };
      pageView: { revisionId?: string };
    };
    expect(proposal.source.kind).toBe("proposal");
    expect(proposal.source).not.toHaveProperty("revisionId");
    expect(proposal.source.proposalId).toBeTruthy();
    expect(proposal.source.proposalStatus).toBe("pending");
  });
});

describe("frozen requests and uncertain retries", () => {
  it("retries a lost manual save with byte-identical body (1e3 kept)", async () => {
    const operationsText = serializeOperations([
      upsertVariableOp("score", { type: "number", default: rawNumber("1e3") }),
    ]);
    const frozen: FrozenRequest = freezeRaw(
      "POST",
      "/api/works/work_1/revisions",
      "req_1",
      `{"requestId":"req_1","baseRevisionId":"rev_1","operations":${operationsText}}`,
    );
    const { fetchFn, calls } = recordingFetch((_call, index) => {
      if (index === 0) {
        throw new TypeError("network down");
      }
      return jsonResponse(201, {
        workId: "work_1",
        revisionId: "rev_2",
        parentRevisionId: "rev_1",
      });
    });
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await expect(client.saveRevision("work_1", frozen)).rejects.toThrow(
      TransportError,
    );
    const saved = await client.saveRevision("work_1", frozen);
    expect(saved.revisionId).toBe("rev_2");
    expect(calls).toHaveLength(2);
    // The retry is the same frozen object: identical bytes, identical
    // requestId, raw literal intact. A re-serialization from parsed
    // values would have sent 1000 instead of 1e3.
    expect(calls[1].body).toBe(calls[0].body);
    expect(calls[1].body).toContain('"default":1e3');
    expect(JSON.parse(calls[1].body ?? "").requestId).toBe("req_1");
  });

  it("carries the frozen request on a lost creator message", async () => {
    const frozen = freezeCreatorMessage("sess_1", "rev_1", "add a room");
    const { fetchFn, calls } = recordingFetch(() => {
      throw new TypeError("connection reset");
    });
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    let caught: unknown;
    try {
      await client.sendCreatorMessage("sess_1", frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(TransportError);
    expect((caught as TransportError).frozen).toBe(frozen);
    expect(calls).toHaveLength(1);
    const sent = JSON.parse(calls[0].body ?? "") as Record<string, unknown>;
    expect(sent.requestId).toBe(frozen.requestId);
    expect(sent.baseRevisionId).toBe("rev_1");
    expect(sent).not.toHaveProperty("selection");
  });

  it("sends empty bodies for proposal apply and reject", async () => {
    const { fetchFn, calls } = recordingFetch(() =>
      jsonResponse(200, { proposalId: "prop_1", status: "applied" }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await client.applyProposal(freezeProposalAction("prop_1", "apply"));
    await client.rejectProposal(freezeProposalAction("prop_1", "reject"));
    expect(calls[0].url).toBe("/api/proposals/prop_1/apply");
    expect(calls[0].body).toBe("");
    expect(calls[1].url).toBe("/api/proposals/prop_1/reject");
    expect(calls[1].body).toBe("");
  });

  it("embeds manual preview operations verbatim, without a requestId", async () => {
    const operationsText = serializeOperations([
      upsertVariableOp("score", { type: "number", default: rawNumber("1e3") }),
    ]);
    const { fetchFn, calls } = recordingFetch(() =>
      jsonResponse(200, {
        source: { kind: "manual", baseRevisionId: "rev_1" },
        pageView: { schemaVersion: 1, stateSequence: 0 },
        chatInputDisabled: true,
      }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await client.preview("work_1", undefined, {
      kind: "manual",
      baseRevisionId: "rev_1",
      operationsText,
    });
    expect(calls[0].body).toContain('"operations":[{"op":"upsert_variable"');
    expect(calls[0].body).toContain('"default":1e3');
    expect(calls[0].body).not.toContain("requestId");
  });

  it("builds play-session creation with a stable requestId", async () => {
    const frozen = freezeCreatePlaySession("work_1", "rev_1");
    const { fetchFn, calls } = recordingFetch(() =>
      jsonResponse(201, {
        sessionId: "play_1",
        dialogueSessionId: "dlg_1",
        workId: "work_1",
        revisionId: "rev_1",
        state: {},
        view: null,
      }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    const result = await client.createPlaySession(frozen);
    expect(result.sessionId).toBe("play_1");
    const sent = JSON.parse(calls[0].body ?? "") as Record<string, unknown>;
    expect(sent.requestId).toBe(frozen.requestId);
    expect(sent.workId).toBe("work_1");
    expect(sent.revisionId).toBe("rev_1");
  });

  it("reports an untyped HTTP failure for a read without inventing a code", async () => {
    // A read has no side effects, so an untyped failure stays an
    // ordinary unknown_error diagnostic. A mutation with the same
    // response is uncertain instead (see the mutation test above):
    // reads and mutations are deliberately distinguished here.
    const { fetchFn } = recordingFetch(
      () => new Response("gateway down", { status: 502 }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await expect(client.getWork("work_1")).rejects.toMatchObject({
      code: "unknown_error",
      status: 502,
    });
  });

  it("treats a truncated 2xx mutation response as uncertain, keeping the frozen request", async () => {
    // A 200 whose body cannot be parsed is not a success: the outcome
    // is unknown, so the caller must get a TransportError carrying
    // the frozen request instead of a raw JSON parse error.
    const frozen = freezeCreatorMessage("sess_1", "rev_1", "add a room");
    const brokenBody = "{not json";
    const { fetchFn } = recordingFetch(() => {
      return new Response(brokenBody, {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    let caught: unknown;
    try {
      await client.sendCreatorMessage("sess_1", frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(TransportError);
    expect((caught as TransportError).frozen).toBe(frozen);
  });

  it("treats an untyped non-2xx mutation response as uncertain, keeping the frozen request", async () => {
    // A proxy 502 (or any unreadable error body) after a committed
    // mutation must not discard the frozen identity as
    // unknown_error: the outcome is unknown, so the caller gets a
    // TransportError carrying the frozen request.
    const frozen = freezeRaw(
      "POST",
      "/api/works/work_1/revisions",
      "req_save_1",
      `{"requestId":"req_save_1","baseRevisionId":"rev_1","operations":[]}`,
    );
    const { fetchFn } = recordingFetch(
      () => new Response("gateway down", { status: 502 }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    let caught: unknown;
    try {
      await client.saveRevision("work_1", frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(TransportError);
    expect((caught as TransportError).frozen).toBe(frozen);
  });

  it("keeps a typed non-2xx mutation error definitive", async () => {
    // A typed envelope came from the server itself, so the mutation
    // did not commit: the caller gets the definitive ApiError, not
    // an uncertain TransportError.
    const frozen = freezeRaw(
      "POST",
      "/api/works/work_1/revisions",
      "req_save_1",
      `{"requestId":"req_save_1","baseRevisionId":"rev_1","operations":[]}`,
    );
    const { fetchFn } = recordingFetch(() =>
      jsonResponse(409, {
        error: {
          code: "stale_revision",
          message: "the head has advanced",
        },
      }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    let caught: unknown;
    try {
      await client.saveRevision("work_1", frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(ApiError);
    expect(caught).not.toBeInstanceOf(TransportError);
    expect((caught as ApiError).code).toBe("stale_revision");
  });

  it("treats a valid JSON mutation response missing its result identity as uncertain", async () => {
    // A syntactically valid {} or null is not a success: the
    // required outcome/identity is missing, so the outcome is
    // unknown and the frozen request is kept for reconciliation.
    const frozen = freezeRaw(
      "POST",
      "/api/works/work_1/revisions",
      "req_save_1",
      `{"requestId":"req_save_1","baseRevisionId":"rev_1","operations":[]}`,
    );
    const client = new LoreFrameClient(
      recordingFetch(() => jsonResponse(201, {})).fetchFn as typeof fetch,
    );
    let caughtEmpty: unknown;
    try {
      await client.saveRevision("work_1", frozen);
    } catch (error) {
      caughtEmpty = error;
    }
    expect(caughtEmpty).toBeInstanceOf(TransportError);
    expect((caughtEmpty as TransportError).frozen).toBe(frozen);

    const clientNull = new LoreFrameClient(
      recordingFetch(() => jsonResponse(201, null)).fetchFn as typeof fetch,
    );
    let caughtNull: unknown;
    try {
      await clientNull.saveRevision("work_1", frozen);
    } catch (error) {
      caughtNull = error;
    }
    expect(caughtNull).toBeInstanceOf(TransportError);
    expect((caughtNull as TransportError).frozen).toBe(frozen);
  });

  it("treats an unexpected 204 for a mutation as uncertain, but accepts it for a close", async () => {
    // A mutation requires a result body: a 204 means the outcome
    // is unknown. A close returns no body by contract, so 204 is
    // its expected success.
    const frozen = freezeRaw(
      "POST",
      "/api/works/work_1/revisions",
      "req_save_1",
      `{"requestId":"req_save_1","baseRevisionId":"rev_1","operations":[]}`,
    );
    const client = new LoreFrameClient(
      recordingFetch(() => new Response(null, { status: 204 }))
        .fetchFn as typeof fetch,
    );
    let caught: unknown;
    try {
      await client.saveRevision("work_1", frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(TransportError);
    expect((caught as TransportError).frozen).toBe(frozen);

    const closer = new LoreFrameClient(
      recordingFetch(() => new Response(null, { status: 204 }))
        .fetchFn as typeof fetch,
    );
    await expect(closer.closeCreatorSession("sess_1")).resolves.toBeUndefined();
  });

  it("treats a malformed proposal outcome as uncertain", async () => {
    // A 200 apply response missing the outcome status is not a
    // success: the proposal may have been applied, so the frozen
    // request is kept instead of reporting a success with no
    // status.
    const frozen = freezeRaw(
      "POST",
      "/api/proposals/prop_1/apply",
      "req_apply_1",
      "",
    );
    const client = new LoreFrameClient(
      recordingFetch(() => jsonResponse(200, { proposalId: "prop_1" }))
        .fetchFn as typeof fetch,
    );
    let caught: unknown;
    try {
      await client.applyProposal(frozen);
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(TransportError);
    expect((caught as TransportError).frozen).toBe(frozen);
  });

  it("replays through the frozen URL, not a rebuilt scope", async () => {
    // The frozen request is the exact scope: a retry must go to
    // frozen.url even if the caller now passes different arguments.
    const frozen: FrozenRequest = freezeRaw(
      "POST",
      "/api/works/work_A/revisions",
      "req_scope",
      `{"requestId":"req_scope","baseRevisionId":"rev_1","operations":[]}`,
    );
    const { fetchFn, calls } = recordingFetch(() =>
      jsonResponse(201, {
        workId: "work_A",
        revisionId: "rev_2",
        parentRevisionId: "rev_1",
      }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    await client.saveRevision("work_B", frozen);
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("/api/works/work_A/revisions");
    expect(calls[0].body).toBe(frozen.body);
  });

  it("describes a structured error with code, details path and message", async () => {
    const { fetchFn } = recordingFetch(() =>
      jsonResponse(422, {
        error: {
          code: "invalid_reference",
          message: "dangling asset reference",
          details: [
            {
              path: "pages.shop.elements[1].assetId",
              code: "invalid_reference",
              message: "asset does not exist",
            },
          ],
        },
      }),
    );
    const client = new LoreFrameClient(fetchFn as typeof fetch);
    let caught: unknown;
    try {
      await client.getWork("work_1");
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(ApiError);
    const { describeApiError } = await import("./index");
    const text = describeApiError(caught);
    expect(text).toContain("invalid_reference");
    expect(text).toContain("pages.shop.elements[1].assetId");
    expect(text).toContain("asset does not exist");
    expect(text).toContain("dangling asset reference");
  });
});

describe("Shared asset upload receipts", () => {
  const requestId = "upload_1";
  const upload = {
    requestId,
    metadata: '{"name":"Scene","role":"background"}',
    file: new File(["fixture"], "scene.png", { type: "image/png" }),
  };
  const shared = { kind: "shared" };

  it.each([
    [204, null],
    [200, { requestId, asset: { catalogId: "", scope: shared } }],
    [200, { requestId, asset: { catalogId: "folder/asset", scope: shared } }],
    [200, { requestId, asset: { catalogId: "asset_1\n", scope: shared } }],
    [200, { requestId, asset: { catalogId: "asset_1", scope: { kind: "system" } } }],
    [200, { requestId, asset: { catalogId: "asset_1" } }],
    [200, { requestId: "other", asset: { catalogId: "asset_1", scope: shared } }],
  ])("rejects malformed upload receipt %s %j", async (status, payload) => {
    const response = status === 204 ? new Response(null, { status }) : jsonResponse(status, payload);
    const { fetchFn } = recordingFetch(() => response);
    await expect(new LoreFrameClient(fetchFn as unknown as typeof fetch).uploadAsset(upload))
      .rejects.toBeInstanceOf(TransportError);
  });

  it("accepts the matching Shared result identity", async () => {
    const receipt = { requestId, asset: { catalogId: "asset_1", scope: shared } };
    const { fetchFn } = recordingFetch(() => jsonResponse(200, receipt));
    await expect(new LoreFrameClient(fetchFn as unknown as typeof fetch).uploadAsset(upload)).resolves.toEqual(receipt);
  });
});
