// Integrated workbench tests (T12 acceptance). A small in-memory
// fake backend implements the real T09/T10 routes the workbench
// calls, so the flows run through the actual client, buffer and
// panels: create/edit/save, lost-response retry with byte-identical
// body, stale-base conflict with dirty-buffer retention, theme
// switching with a dirty buffer, assistant proposal review/apply,
// 422 no-valid-candidate, restore and play entry.

import { StrictMode } from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { createNavigation } from "../application/navigation";
import { SavedWorkEntry } from "../application/SavedWorkEntry";
import { LoreFrameClient } from "../api";
import { Workbench } from "./Workbench";
import { PlayEntry } from "./PlayEntry";
import { applyOperations } from "./operations";
import type { Operation, ProposalDetail, WorkDefinition } from "../api";

interface FakeRevision {
  id: string;
  parentId: string | null;
  source: string;
  title: string;
  createdAt: string;
  definition: WorkDefinition;
}

interface FakeProposal {
  id: string;
  workId: string;
  baseRevisionId: string;
  status: "pending" | "applied" | "rejected" | "conflicted";
  appliedRevisionId?: string;
  candidate: WorkDefinition;
  operations: Operation[];
  diff: ProposalDetail["diff"];
  requestId: string;
  sourceRunId: string;
  sourceSessionId: string;
}

interface FakeWork {
  id: string;
  headRevisionId: string;
  revisions: FakeRevision[];
  proposals: FakeProposal[];
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errorResponse(
  status: number,
  code: string,
  message: string,
  context?: Record<string, unknown>,
): Response {
  return jsonResponse(status, {
    error: { code, message, ...(context ? { context } : {}) },
  });
}

function chatDefinition(title: string, name: string, persona: string, opening: string): WorkDefinition {
  return {
    schemaVersion: 1,
    title,
    characters: { keeper: { name, persona } },
    opening: { characterId: "keeper", text: opening },
    entryPageId: "chat",
    variables: {},
    pages: {
      chat: {
        title: "Messages",
        layout: { kind: "chat", characterId: "keeper" },
        elements: [],
      },
    },
    actions: {},
    worldbook: {},
    assets: {},
  };
}

function chatPageView(revisionId: string | undefined, title: string) {
  return {
    schemaVersion: 1,
    ...(revisionId ? { revisionId } : {}),
    stateSequence: 0,
    page: {
      id: "chat",
      title,
      layout: { kind: "chat", characterId: "keeper" },
      elements: [],
    },
    character: { id: "keeper", name: "Mira" },
  };
}

/** One page of a list endpoint: cursor is the decimal start offset. */
function paginate<T>(items: T[], limit: number | undefined, cursor: string | undefined): { items: T[]; nextCursor?: string } {
  const start = cursor ? Number.parseInt(cursor, 10) : 0;
  const page = limit ?? 20;
  const slice = items.slice(start, start + page);
  const next = start + slice.length < items.length ? String(start + slice.length) : undefined;
  return next ? { items: slice, nextCursor: next } : { items: slice };
}

class FakeBackend {
  works = new Map<string, FakeWork>();
  workCounter = 0;
  revisionCounter = 0;
  proposalCounter = 0;
  sessionCounter = 0;
  playCounter = 0;
  playSnapshots = new Map<string, { snapshot: unknown; opening: string }>();
  /** Number of upcoming save attempts that fail at transport level. */
  saveTransportFailures = 0;
  /** Number of upcoming work reads (GET /api/works/:id) that fail at transport level. */
  workReadFailures = 0;
  /** When set, the next creator message with this input fails this way. */
  creatorFailure:
    | "none"
    | "transport"
    | "not_found"
    | "outcome_unavailable"
    | "busy"
    | "capacity_admitted"
    | "capacity_rejected" = "none";
  /** Per-work artificial delay (ms) for work/revision reads. */
  delaysByWork = new Map<string, number>();
  /**
   * Artificial delays (ms) by "METHOD path" pattern, for
   * interleaving tests. A pattern path ending in "/" is a prefix
   * match; otherwise it is an exact match.
   */
  delaysByUrl = new Map<string, number>();
  /** Number of upcoming proposal apply/reject attempts that fail at transport level. */
  applyTransportFailures = 0;
  /** Number of upcoming restore attempts that fail at transport level. */
  restoreTransportFailures = 0;
  /** Number of upcoming creator session closes that fail with a 500. */
  closeCreatorFailures = 0;
  /** Creator/play session ids closed by the client. */
  closedCreatorSessions: string[] = [];
  closedPlaySessions: string[] = [];

  private nextWorkId(): string {
    this.workCounter += 1;
    return `work_${this.workCounter}`;
  }

  private nextRevisionId(): string {
    this.revisionCounter += 1;
    return `rev_${this.revisionCounter}`;
  }

  async handle(url: string, init?: RequestInit): Promise<Response> {
    const method = init?.method ?? "GET";
    const body =
      typeof init?.body === "string" && init.body.length > 0
        ? JSON.parse(init.body)
        : undefined;
    const parsed = new URL(url, "http://127.0.0.1");
    const path = parsed.pathname;

    // Artificial per-pattern delays for interleaving tests.
    for (const [pattern, ms] of this.delaysByUrl) {
      const space = pattern.indexOf(" ");
      const patternMethod = space >= 0 ? pattern.slice(0, space) : "";
      const patternPath = space >= 0 ? pattern.slice(space + 1) : pattern;
      const methodMatches = patternMethod === "" || patternMethod === method;
      const pathMatches = patternPath.endsWith("/")
        ? path.startsWith(patternPath)
        : path === patternPath;
      if (methodMatches && pathMatches && ms > 0) {
        await new Promise((resolve) => setTimeout(resolve, ms));
      }
    }

    if (path === "/api/capabilities" && method === "GET") {
      return jsonResponse(200, {
        schemaVersion: 1,
        layouts: [
          { kind: "chat", description: "", requiredFields: ["characterId"], forbiddenFields: ["backgroundAssetId", "aspectRatio"], flowOnly: true },
          { kind: "scene", description: "", requiredFields: ["backgroundAssetId", "aspectRatio"], forbiddenFields: ["characterId"], flowOnly: false },
        ],
        components: [],
        effects: [
          { kind: "set", description: "", requiredFields: ["variable", "value"], forbiddenFields: [] },
          { kind: "navigate", description: "", requiredFields: ["pageId"], forbiddenFields: [] },
          { kind: "notify", description: "", requiredFields: ["text"], forbiddenFields: [] },
        ],
        variableTypes: [
          { type: "boolean", description: "" },
          { type: "integer", description: "" },
          { type: "number", description: "" },
          { type: "string", description: "" },
        ],
      });
    }
    if (path === "/api/assets" && method === "GET") {
      return jsonResponse(200, {
        items: [
          { catalogId: "bookshop_v1", kind: "image", width: 1500, height: 1000, aspectRatio: 1.5 },
        ],
      });
    }
    if (path === "/api/works" && method === "GET") {
      const limit = parsed.searchParams.get("limit");
      const page = paginate(
        [...this.works.values()].map((work) => ({
          workId: work.id,
          headRevisionId: work.headRevisionId,
          title: work.revisions.find((r) => r.id === work.headRevisionId)?.title ?? "",
          createdAt: "2026-12-05T00:00:00Z",
          updatedAt: "2026-12-05T00:00:00Z",
        })),
        limit ? Number.parseInt(limit, 10) : undefined,
        parsed.searchParams.get("cursor") ?? undefined,
      );
      return jsonResponse(200, page);
    }
    if (path === "/api/works" && method === "POST") {
      const workId = this.nextWorkId();
      const revisionId = this.nextRevisionId();
      const definition = chatDefinition(
        body.title,
        body.character.name,
        body.character.persona,
        body.opening,
      );
      const work: FakeWork = {
        id: workId,
        headRevisionId: revisionId,
        revisions: [
          {
            id: revisionId,
            parentId: null,
            source: "create",
            title: body.title,
            createdAt: "2026-12-05T00:00:00Z",
            definition,
          },
        ],
        proposals: [],
      };
      this.works.set(workId, work);
      return jsonResponse(201, { workId, revisionId });
    }

    const workMatch = path.match(/^\/api\/works\/([^/]+)(.*)$/);
    if (workMatch) {
      const workId = decodeURIComponent(workMatch[1]);
      const rest = workMatch[2];
      const work = this.works.get(workId);
      if (!work) return errorResponse(404, "work_not_found", "work not found");
      const head = work.revisions.find((r) => r.id === work.headRevisionId);
      if (!head) return errorResponse(404, "revision_not_found", "head not found");

      if (rest === "" && method === "GET") {
        if (this.workReadFailures > 0) {
          this.workReadFailures -= 1;
          throw new TypeError("network down");
        }
        const delay = this.delaysByWork.get(workId) ?? 0;
        if (delay > 0) {
          await new Promise((resolve) => setTimeout(resolve, delay));
        }
        return jsonResponse(200, {
          workId,
          headRevisionId: work.headRevisionId,
          title: head.title,
          createdAt: "2026-12-05T00:00:00Z",
          updatedAt: "2026-12-05T00:00:00Z",
        });
      }
      if (rest === "/revisions" && method === "GET") {
        const limit = parsed.searchParams.get("limit");
        return jsonResponse(200, paginate(
          work.revisions.map((r) => ({
            workId,
            revisionId: r.id,
            parentRevisionId: r.parentId ?? undefined,
            source: r.source,
            title: r.title,
            createdAt: r.createdAt,
          })),
          limit ? Number.parseInt(limit, 10) : undefined,
          parsed.searchParams.get("cursor") ?? undefined,
        ));
      }
      const revisionMatch = rest.match(/^\/revisions\/([^/]+)$/);
      if (revisionMatch && method === "GET") {
        const delay = this.delaysByWork.get(workId) ?? 0;
        if (delay > 0) {
          await new Promise((resolve) => setTimeout(resolve, delay));
        }
        const revision = work.revisions.find(
          (r) => r.id === decodeURIComponent(revisionMatch[1]),
        );
        if (!revision) return errorResponse(404, "revision_not_found", "revision not found");
        return jsonResponse(200, {
          workId,
          revisionId: revision.id,
          parentRevisionId: revision.parentId ?? undefined,
          source: revision.source,
          title: revision.title,
          createdAt: revision.createdAt,
          definition: revision.definition,
        });
      }
      if (rest === "/revisions" && method === "POST") {
        if (this.saveTransportFailures > 0) {
          this.saveTransportFailures -= 1;
          throw new TypeError("network down");
        }
        if (body.baseRevisionId !== work.headRevisionId) {
          return errorResponse(409, "stale_revision", "base revision is not the head", {
            currentHeadRevisionId: work.headRevisionId,
          });
        }
        let candidate: WorkDefinition;
        try {
          candidate = applyOperations(head.definition, body.operations as Operation[]);
        } catch (error) {
          return errorResponse(422, "invalid_work", String(error));
        }
        const revisionId = this.nextRevisionId();
        work.revisions.push({
          id: revisionId,
          parentId: work.headRevisionId,
          source: "manual",
          title: candidate.title,
          createdAt: "2026-12-05T00:00:00Z",
          definition: candidate,
        });
        work.headRevisionId = revisionId;
        return jsonResponse(201, { workId, revisionId, parentRevisionId: head.id });
      }
      if (rest === "/restore" && method === "POST") {
        if (this.restoreTransportFailures > 0) {
          this.restoreTransportFailures -= 1;
          throw new TypeError("network down");
        }
        if (body.baseRevisionId !== work.headRevisionId) {
          return errorResponse(409, "stale_revision", "base revision is not the head", {
            currentHeadRevisionId: work.headRevisionId,
          });
        }
        const source = work.revisions.find((r) => r.id === body.sourceRevisionId);
        if (!source) return errorResponse(404, "revision_not_found", "source revision not found");
        const revisionId = this.nextRevisionId();
        work.revisions.push({
          id: revisionId,
          parentId: work.headRevisionId,
          source: "restore",
          title: source.title,
          createdAt: "2026-12-05T00:00:00Z",
          definition: JSON.parse(JSON.stringify(source.definition)) as WorkDefinition,
        });
        work.headRevisionId = revisionId;
        return jsonResponse(201, { workId, revisionId, parentRevisionId: head.id });
      }
      if (rest === "/preview" && method === "POST") {
        const source = body.source as { kind: string; revisionId?: string; baseRevisionId?: string; proposalId?: string; operations?: Operation[] };
        // The preview returns the PageView for the requested page;
        // a page that does not exist in the source definition is a
        // 404, the same as the real server's invalid reference.
        const pageViewFor = (definition: WorkDefinition, revisionId: string | undefined, sourceOut: Record<string, unknown>) => {
          const pageId = typeof body.pageId === "string" ? body.pageId : definition.entryPageId;
          const page = definition.pages[pageId];
          if (!page) {
            return errorResponse(404, "invalid_reference", `page ${pageId} not found`);
          }
          return jsonResponse(200, {
            source: sourceOut,
            pageView: {
              schemaVersion: 1,
              ...(revisionId ? { revisionId } : {}),
              stateSequence: 0,
              page: { id: pageId, title: page.title, layout: page.layout, elements: page.elements },
              ...(page.layout.kind === "chat"
                ? { character: { id: page.layout.characterId ?? "", name: definition.characters[page.layout.characterId ?? ""]?.name ?? "" } }
                : {}),
            },
            chatInputDisabled: true,
          });
        };
        if (source.kind === "revision") {
          const revision = work.revisions.find((r) => r.id === source.revisionId);
          if (!revision) return errorResponse(404, "revision_not_found", "revision not found");
          return pageViewFor(revision.definition, revision.id, { kind: "revision", revisionId: revision.id });
        }
        if (source.kind === "manual") {
          const base = work.revisions.find((r) => r.id === source.baseRevisionId);
          if (!base) return errorResponse(404, "revision_not_found", "base not found");
          let candidate: WorkDefinition;
          try {
            candidate = applyOperations(base.definition, source.operations ?? []);
          } catch (error) {
            return errorResponse(422, "invalid_work", String(error));
          }
          return pageViewFor(candidate, undefined, { kind: "manual", baseRevisionId: base.id });
        }
        if (source.kind === "proposal") {
          const proposal = work.proposals.find((p) => p.id === source.proposalId);
          if (!proposal) return errorResponse(404, "proposal_not_found", "proposal not found");
          return pageViewFor(proposal.candidate, undefined, { kind: "proposal", baseRevisionId: proposal.baseRevisionId, proposalId: proposal.id, proposalStatus: proposal.status });
        }
        return errorResponse(400, "invalid_input", "unknown preview source");
      }
      if (rest === "/proposals" && method === "GET") {
        const limit = parsed.searchParams.get("limit");
        return jsonResponse(200, paginate(
          work.proposals.map((p) => ({
            proposalId: p.id,
            workId,
            baseRevisionId: p.baseRevisionId,
            status: p.status,
            appliedRevisionId: p.appliedRevisionId,
            createdAt: "2026-12-05T00:00:00Z",
          })),
          limit ? Number.parseInt(limit, 10) : undefined,
          parsed.searchParams.get("cursor") ?? undefined,
        ));
      }
      if (rest === "/creator-sessions" && method === "POST") {
        this.sessionCounter += 1;
        return jsonResponse(201, {
          sessionId: `creator_${this.sessionCounter}`,
          workId,
          attempts: 0,
          pending: false,
          createdAt: "2026-12-05T00:00:00Z",
          lastActivityAt: "2026-12-05T00:00:00Z",
        });
      }
    }

    const creatorMatch = path.match(/^\/api\/creator-sessions\/([^/]+)\/messages$/);
    if (creatorMatch && method === "POST") {
      const sessionId = decodeURIComponent(creatorMatch[1]);
      if (this.creatorFailure === "not_found") {
        return errorResponse(404, "session_not_found", "session is gone");
      }
      if (this.creatorFailure === "transport") {
        throw new TypeError("network down");
      }
      if (this.creatorFailure === "outcome_unavailable") {
        return errorResponse(500, "outcome_unavailable", "the outcome of the previous attempt is unavailable");
      }
      if (this.creatorFailure === "busy") {
        return errorResponse(409, "busy", "the session is busy with another attempt");
      }
      if (this.creatorFailure === "capacity_admitted") {
        return errorResponse(429, "capacity_exceeded", "the admitted Run exceeded capacity", {
          runRef: { runId: "run_9", sessionId },
          runStatus: "completed",
        });
      }
      if (this.creatorFailure === "capacity_rejected") {
        return errorResponse(429, "capacity_exceeded", "no capacity to start a Run");
      }
      const input = String(body.input ?? "");
      const workId = body.baseRevisionId
        ? [...this.works.values()].find((w) =>
            w.revisions.some((r) => r.id === body.baseRevisionId),
          )?.id
        : undefined;
      const work = workId ? this.works.get(workId) : undefined;
      if (input.includes("no valid")) {
        return errorResponse(422, "no_valid_candidate", "proposal rejected (candidate): invalid_reference at pages.chat.elements[1].actionId;", {
          runRef: { runId: "run_1", sessionId },
          runStatus: "completed",
        });
      }
      if (input.includes("new page") && work) {
        const head = work.revisions.find((r) => r.id === work.headRevisionId);
        if (!head) return errorResponse(404, "revision_not_found", "head not found");
        const candidate = applyOperations(head.definition, [
          {
            op: "upsert_page",
            id: "shop",
            page: {
              title: "The Shop",
              layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
            },
          },
        ]);
        this.proposalCounter += 1;
        const proposalId = `prop_${this.proposalCounter}`;
        work.proposals.push({
          id: proposalId,
          workId: work.id,
          baseRevisionId: head.id,
          status: "pending",
          candidate,
          operations: [
            {
              op: "upsert_page",
              id: "shop",
              page: {
                title: "The Shop",
                layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
              },
            },
          ],
          diff: {
            changes: [
              { kind: "page", id: "shop", status: "added", fields: ["title", "layout"], before: undefined, after: candidate.pages.shop },
            ],
            elementOrder: [],
          },
          requestId: body.requestId,
          sourceRunId: "run_1",
          sourceSessionId: sessionId,
        });
        return jsonResponse(200, {
          runRef: { sessionId, runId: "run_1" },
          runStatus: "completed",
          outcome: "proposal_saved",
          proposalId,
          proposalStatus: "pending",
        });
      }
      if (input.includes("proposal") && work) {
        const head = work.revisions.find((r) => r.id === work.headRevisionId);
        if (!head) return errorResponse(404, "revision_not_found", "head not found");
        const candidate = applyOperations(head.definition, [
          {
            op: "upsert_character",
            id: "keeper",
            character: { name: "Mira", persona: "A patient shopkeeper, revised by the creator." },
          },
        ]);
        this.proposalCounter += 1;
        const proposalId = `prop_${this.proposalCounter}`;
        work.proposals.push({
          id: proposalId,
          workId: work.id,
          baseRevisionId: head.id,
          status: "pending",
          candidate,
          operations: [
            {
              op: "upsert_character",
              id: "keeper",
              character: { name: "Mira", persona: "A patient shopkeeper, revised by the creator." },
            },
          ],
          diff: {
            changes: [
              {
                kind: "character",
                id: "keeper",
                status: "updated",
                fields: ["persona"],
                before: head.definition.characters.keeper,
                after: candidate.characters.keeper,
              },
            ],
            elementOrder: [],
          },
          requestId: body.requestId,
          sourceRunId: "run_1",
          sourceSessionId: sessionId,
        });
        return jsonResponse(200, {
          runRef: { sessionId, runId: "run_1" },
          runStatus: "completed",
          outcome: "proposal_saved",
          proposalId,
          proposalStatus: "pending",
        });
      }
      return jsonResponse(200, {
        runRef: { sessionId, runId: "run_1" },
        runStatus: "completed",
        outcome: "answer",
        reply: "Sure, here is a thought.",
      });
    }

    const creatorDelete = path.match(/^\/api\/creator-sessions\/([^/]+)$/);
    if (creatorDelete && method === "DELETE") {
      if (this.closeCreatorFailures > 0) {
        this.closeCreatorFailures -= 1;
        return errorResponse(500, "execution_failed", "close failed");
      }
      this.closedCreatorSessions.push(decodeURIComponent(creatorDelete[1]));
      return new Response(null, { status: 204 });
    }
    const proposalMatch = path.match(/^\/api\/proposals\/([^/]+)$/);
    if (proposalMatch && method === "GET") {
      const proposal = [...this.works.values()]
        .flatMap((w) => w.proposals)
        .find((p) => p.id === decodeURIComponent(proposalMatch[1]));
      if (!proposal) return errorResponse(404, "proposal_not_found", "proposal not found");
      return jsonResponse(200, {
        proposalId: proposal.id,
        workId: proposal.workId,
        baseRevisionId: proposal.baseRevisionId,
        status: proposal.status,
        appliedRevisionId: proposal.appliedRevisionId,
        createdAt: "2026-12-05T00:00:00Z",
        sourceSessionId: proposal.sourceSessionId,
        sourceRunId: proposal.sourceRunId,
        requestId: proposal.requestId,
        candidate: proposal.candidate,
        operations: proposal.operations,
        diff: proposal.diff,
        validation: { valid: true },
      });
    }
    const applyMatch = path.match(/^\/api\/proposals\/([^/]+)\/(apply|reject)$/);
    if (applyMatch && method === "POST") {
      if (this.applyTransportFailures > 0) {
        this.applyTransportFailures -= 1;
        throw new TypeError("network down");
      }
      const proposal = [...this.works.values()]
        .flatMap((w) => w.proposals)
        .find((p) => p.id === decodeURIComponent(applyMatch[1]));
      if (!proposal) return errorResponse(404, "proposal_not_found", "proposal not found");
      const work = this.works.get(proposal.workId);
      if (!work) return errorResponse(404, "work_not_found", "work not found");
      if (proposal.status !== "pending") {
        return errorResponse(409, "proposal_terminal", "proposal is terminal", {
          proposalId: proposal.id,
          proposalStatus: proposal.status,
          currentHeadRevisionId: work.headRevisionId,
        });
      }
      if (applyMatch[2] === "reject") {
        proposal.status = "rejected";
        return jsonResponse(200, { proposalId: proposal.id, status: "rejected" });
      }
      if (proposal.baseRevisionId !== work.headRevisionId) {
        proposal.status = "conflicted";
        return errorResponse(409, "stale_revision", "base revision is not the head", {
          proposalId: proposal.id,
          proposalStatus: "conflicted",
          currentHeadRevisionId: work.headRevisionId,
        });
      }
      const revisionId = this.nextRevisionId();
      work.revisions.push({
        id: revisionId,
        parentId: work.headRevisionId,
        source: "ai",
        title: proposal.candidate.title,
        createdAt: "2026-12-05T00:00:00Z",
        definition: proposal.candidate,
      });
      work.headRevisionId = revisionId;
      proposal.status = "applied";
      proposal.appliedRevisionId = revisionId;
      return jsonResponse(200, { proposalId: proposal.id, status: "applied", appliedRevisionId: revisionId });
    }

    if (path === "/api/play-sessions" && method === "POST") {
      this.playCounter += 1;
      const work = this.works.get(body.workId);
      const revision = work?.revisions.find((r) => r.id === body.revisionId);
      if (!revision) return errorResponse(404, "revision_not_found", "revision not found");
      const result = {
        sessionId: `play_${this.playCounter}`,
        dialogueSessionId: `dlg_${this.playCounter}`,
        workId: body.workId,
        revisionId: body.revisionId,
        state: { currentPageId: "chat", stateSequence: 0, values: {} },
        view: chatPageView(body.revisionId, revision.definition.pages.chat.title),
      };
      this.playSnapshots.set(result.sessionId, {
        snapshot: { ...result, busy: false, actionCount: 0, turnCount: 0, eventCount: 0 },
        opening: revision.definition.opening.text,
      });
      return jsonResponse(201, result);
    }
    const playDelete = path.match(/^\/api\/play-sessions\/([^/]+)$/);
    const playFeed = path.match(/^\/api\/play-sessions\/([^/]+)\/feed$/);
    if (playFeed && method === "GET") {
      const entry = this.playSnapshots.get(decodeURIComponent(playFeed[1]));
      return entry ? jsonResponse(200, { entries: [
        { kind: "opening", sequence: 0, role: "assistant", text: entry.opening },
      ] }) : errorResponse(404, "session_not_found", "play session not found");
    }
    if (playDelete && method === "GET") {
      const entry = this.playSnapshots.get(decodeURIComponent(playDelete[1]));
      return entry ? jsonResponse(200, entry.snapshot) : errorResponse(404, "session_not_found", "play session not found");
    }
    if (playDelete && method === "DELETE") {
      this.closedPlaySessions.push(decodeURIComponent(playDelete[1]));
      return new Response(null, { status: 204 });
    }
    return errorResponse(404, "not_found", `no fake route for ${method} ${path}`);
  }
}

function setupBackend() {
  const backend = new FakeBackend();
  const calls: { url: string; method: string; body: string | undefined }[] = [];
  // Hold an individual GET response after the backend has produced it.
  // This makes selection/mutation interleavings deterministic without sleeps.
  const heldReads = new Map<string, () => Promise<void>>();
  const holdNextResponse = (method: string, url: string) => {
    let release!: () => void;
    let started!: () => void;
    let finished!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    const requested = new Promise<void>((resolve) => { started = resolve; });
    const returned = new Promise<void>((resolve) => { finished = resolve; });
    heldReads.set(method + " " + url, async () => {
      started();
      await gate;
      finished();
    });
    return { requested, release, returned };
  };
  const fetchFn = vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    calls.push({
      url,
      method,
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    const key = method + " " + url;
    const hold = heldReads.get(key);
    if (hold) heldReads.delete(key);
    const response = await backend.handle(url, init);
    if (hold) await hold();
    return response;
  });
  vi.stubGlobal("fetch", fetchFn);
  const holdNextRead = (url: string) => holdNextResponse("GET", url);
  return { backend, calls, fetchFn, holdNextRead, holdNextResponse };
}

async function createWorkThroughUi(user: ReturnType<typeof userEvent.setup>) {
  await openWorkTools(user);
  await user.click(screen.getByRole("button", { name: "New work" }));
  await user.type(screen.getByLabelText("Title"), "The Quiet Bookshop");
  await user.type(screen.getByLabelText("Character name"), "Mira");
  await user.type(
    screen.getByLabelText("Character persona"),
    "A patient shopkeeper.",
  );
  await user.type(screen.getByLabelText("Opening text"), "Welcome.");
  await user.click(screen.getByRole("button", { name: "Create work" }));
  await waitFor(() =>
    expect(screen.getByText("The Quiet Bookshop", { selector: "h2" })).toBeInTheDocument(),
  );
}

// A second saved revision (so the first is historical) and a
// pending proposal against the new head, for interleaving tests.
async function saveSecondRevisionAndPropose(
  user: ReturnType<typeof userEvent.setup>,
) {
  await user.click(screen.getByRole("button", { name: "Title" }));
  const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
  await user.clear(titleInput);
  await user.type(titleInput, "The Quiet Bookshop, Revised");
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(screen.getByText(/Saved as revision rev_2/)).toBeInTheDocument(),
  );
  await user.type(
    screen.getByLabelText("Message to the creator"),
    "please make a proposal to add a new page",
  );
  await user.click(screen.getByRole("button", { name: "AI Create" }));
  await user.click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() =>
    expect(screen.getByText("Proposal review")).toBeInTheDocument(),
  );
}

async function openWorkTools(user: ReturnType<typeof userEvent.setup>) {
  const summary = screen.queryByText("Work tools", { selector: "summary" });
  if (summary && !summary.closest("details")?.open) await user.click(summary);
}

async function openAdvanced(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: "Advanced" }));
}

describe("workbench", () => {
  it("creates a work, edits the title, saves and shows the new head", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    expect(screen.getByText("● Unsaved edits")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
  });

  it("keeps dirty edits on a lost save response and retries byte-identically", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    backend.saveTransportFailures = 1;
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "Retry Title");

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved save for work work_1/),
      ).toBeInTheDocument(),
    );
    // The buffer is kept: the edited title is still there.
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "Retry Title",
    );
    const saveCalls = calls.filter(
      (c) => c.url.endsWith("/revisions") && c.method === "POST",
    );
    expect(saveCalls).toHaveLength(1);

    await user.click(screen.getByRole("button", { name: "Retry the same save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    const retryCalls = calls.filter(
      (c) => c.url.endsWith("/revisions") && c.method === "POST",
    );
    expect(retryCalls).toHaveLength(2);
    expect(retryCalls[1].body).toBe(retryCalls[0].body);
  });

  it("rejects a stale save, keeps the buffer and reloads the head on request", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Another client advances the head behind the editor's back.
    const work = [...backend.works.values()][0];
    const head = work.revisions.find((r) => r.id === work.headRevisionId);
    if (!head) throw new Error("no head");
    const advanced = {
      ...head,
      id: "rev_external",
      definition: { ...head.definition, title: "External Title" },
    };
    work.revisions.push(advanced as FakeRevision);
    work.headRevisionId = "rev_external";

    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "Stale Edit");

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Stale base/)).toBeInTheDocument(),
    );
    // The dirty buffer survives: no silent rebase, no lost edit.
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "Stale Edit",
    );
    expect(screen.getByText("● Unsaved edits")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Reload head/ }));
    await waitFor(() =>
      expect(
        screen.getByText(/The current head is rev_external/),
      ).toBeInTheDocument(),
    );
    // The authoritative head is installed separately from the pinned
    // draft. A known stale draft must not issue another save.
    expect(screen.getByLabelText("Title")).toHaveValue("Stale Edit");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.queryByText(/Head sync required/)).not.toBeInTheDocument();
    await openWorkTools(user);
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.click(screen.getByRole("button", { name: "Discard and continue" }));
    expect(screen.getByLabelText("Title")).toHaveValue("External Title");
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
  });

  it("ignores a delayed load of a work that is no longer open", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    // Two works seeded before render; A's reads are slow.
    const workAId = "work_1";
    backend.works.set(workAId, {
      id: workAId,
      headRevisionId: "rev_a1",
      revisions: [
        { id: "rev_a1", parentId: null, source: "create", title: "The Quiet Bookshop", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("The Quiet Bookshop", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    backend.delaysByWork.set(workAId, 60);
    render(<Workbench />);
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: "Continue editing" })).toHaveLength(2),
    );

    // Open A from the list (slow load starts), then switch to B
    // (fast) before A's response arrives: A's late response must
    // not overwrite B's display.
    await user.click(screen.getAllByRole("button", { name: "Continue editing" })[0]);
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
    // Wait out the delayed A response and confirm B still shows.
    await new Promise((resolve) => setTimeout(resolve, 250));
    expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument();
    expect(screen.queryByText("The Quiet Bookshop", { selector: "h2" })).not.toBeInTheDocument();
  });

  it("does not let a creator session or pending message cross works", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "hello creator",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    expect(backend.closedCreatorSessions).toHaveLength(0);

    // Switch works: the assistant panel is keyed by work, so the old
    // session is closed on switch and the new work starts clean.
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
    expect(backend.closedCreatorSessions).toEqual(["creator_1"]);
    expect(screen.queryByText("Sure, here is a thought.")).not.toBeInTheDocument();
    expect(
      (screen.getByLabelText("Message to the creator") as HTMLTextAreaElement).value,
    ).toBe("");
  });

  it("keeps a lost creator message frozen and blocks a new send until replay or abandon", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    backend.creatorFailure = "transport";
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "lost message",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/response was lost/)).toBeInTheDocument(),
    );
    // The unsent input is retained and Send is blocked while the
    // frozen request is unresolved.
    expect(
      (screen.getByLabelText("Message to the creator") as HTMLTextAreaElement).value,
    ).toBe("lost message");
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "Discard lost request" }),
    ).toBeInTheDocument();

    // Replay reuses the same frozen request (same requestId).
    backend.creatorFailure = "none";
    await user.click(screen.getByRole("button", { name: "Retry the same message" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    const messageCalls = calls.filter(
      (c) => c.url.includes("/creator-sessions/") && c.url.endsWith("/messages"),
    );
    expect(messageCalls).toHaveLength(2);
    expect(JSON.parse(messageCalls[1].body ?? "{}").requestId).toBe(
      JSON.parse(messageCalls[0].body ?? "{}").requestId,
    );
  });

  it("reuses one creation identity when a creator session creation response is lost", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Fail only the first creation attempt at transport level by
    // making the fake throw once for POST /creator-sessions.
    const originalHandle = backend.handle.bind(backend);
    let creationAttempts = 0;
    backend.handle = async (url: string, init?: RequestInit) => {
      if (url.includes("/creator-sessions") && (init?.method ?? "GET") === "POST") {
        creationAttempts += 1;
        if (creationAttempts === 1) {
          throw new TypeError("network down");
        }
      }
      return originalHandle(url, init);
    };

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "hello creator",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/response was lost/)).toBeInTheDocument(),
    );
    // The frozen creation is retried with the same requestId, not a
    // fresh one, so no second session is created.
    await user.click(screen.getByRole("button", { name: "Retry the same message" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    const creationCalls = calls.filter(
      (c) => c.url.includes("/creator-sessions") && c.method === "POST" && !c.url.endsWith("/messages"),
    );
    expect(creationCalls).toHaveLength(2);
    expect(JSON.parse(creationCalls[1].body ?? "{}").requestId).toBe(
      JSON.parse(creationCalls[0].body ?? "{}").requestId,
    );
    expect(backend.sessionCounter).toBe(1);
  });

  it("distinguishes an admitted capacity failure from a pre-admission rejection", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    backend.creatorFailure = "capacity_admitted";
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "busy creator",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/capacity_exceeded/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/admitted Run/)).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Retry the same message" }),
    ).toBeInTheDocument();

    backend.creatorFailure = "capacity_rejected";
    await user.click(screen.getByRole("button", { name: "Discard lost request" }));
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "try again",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/capacity_exceeded/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/before admission/)).toBeInTheDocument();
  });

  it("keeps a busy creator message frozen for a same-ID retry", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    backend.creatorFailure = "busy";
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "busy message",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(
        screen.getByText(/retry the same message with the same request ID/),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Retry the same message" }),
    ).toBeInTheDocument();

    backend.creatorFailure = "none";
    await user.click(screen.getByRole("button", { name: "Retry the same message" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    const messageCalls = calls.filter(
      (c) => c.url.includes("/creator-sessions/") && c.url.endsWith("/messages"),
    );
    expect(messageCalls).toHaveLength(2);
    expect(JSON.parse(messageCalls[1].body ?? "{}").requestId).toBe(
      JSON.parse(messageCalls[0].body ?? "{}").requestId,
    );
  });

  it("blocks save while a field is invalid even when the buffer is dirty", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    // The applied proposal added a scene page "The Shop".
    await user.click(screen.getByRole("button", { name: "The Shop" }));
    // A valid edit first, so the buffer is dirty.
    const titleInput = screen.getByLabelText("Page title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Shop, Revised");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    // An invalid aspect ratio blocks the save instead of silently
    // submitting the previous value.
    const ratioInput = screen.getByLabelText("Aspect ratio (width / height)");
    await user.clear(ratioInput);
    await user.type(ratioInput, "not-a-number");
    expect(screen.getByText(/not a JSON number/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    // Correcting the value re-enables the save.
    await user.clear(ratioInput);
    await user.type(ratioInput, "1.5");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("removing an invalid rectangle unblocks the save instead of leaving it blocked", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A scene page with a button element carrying a rectangle.
    await user.click(screen.getByRole("button", { name: "Add page or scene" }));
    await user.click(screen.getByRole("button", { name: "Add chat page" }));
    const chatGuide = within(screen.getByRole("region", { name: "Add chat page" }));
    await user.type(chatGuide.getByLabelText("Page title"), "New page");
    const character = chatGuide.getByLabelText("Character") as HTMLSelectElement;
    await user.selectOptions(character, character.options[1]);
    await user.click(chatGuide.getByRole("button", { name: "Add to draft" }));
    await user.selectOptions(screen.getByLabelText("Layout kind"), "scene");
    await user.click(screen.getByRole("button", { name: "Add text to New page" }));
    const textGuide = within(screen.getByRole("region", { name: "Add text" }));
    await user.type(textGuide.getByLabelText("Text"), "New text");
    await user.click(textGuide.getByRole("button", { name: "Add to draft" }));
    await user.selectOptions(screen.getByLabelText("Element kind"), "button");
    await user.click(screen.getByRole("button", { name: "Remove rectangle" }));
    await user.click(screen.getByRole("button", { name: "Add rectangle" }));
    // An invalid rectangle coordinate blocks the save.
    const xInput = screen.getByLabelText("x") as HTMLInputElement;
    await user.clear(xInput);
    await user.type(xInput, "not-a-number");
    expect(screen.getByText(/not a JSON number/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    // Removing the rectangle removes the invalid field with it:
    // the validity key must unregister, not keep the save blocked
    // forever. The buffer is still dirty from the element addition.
    await user.click(screen.getByRole("button", { name: "Remove rectangle" }));
    expect(screen.queryByRole("button", { name: "Remove rectangle" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("blocks adding a resource while a field is invalid instead of losing the invalid text", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Select the shop page via a proposal so the aspect-ratio
    // field is present, then make it invalid.
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "The Shop" }));
    const ratioInput = screen.getByLabelText("Aspect ratio (width / height)") as HTMLInputElement;
    await user.clear(ratioInput);
    await user.type(ratioInput, "not-a-number");
    expect(screen.getByText(/not a JSON number/)).toBeInTheDocument();
    // Adding a resource would unmount the invalid form and lose
    // the text: the draft guard blocks it instead, with an error.
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add variable" }));
    expect(ratioInput.value).toBe("not-a-number");
    expect(screen.getByText(/not a JSON number/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /variable_/ })).not.toBeInTheDocument();
    expect(screen.getByText("Fix the invalid field value, or discard the form, before adding a resource.")).toBeInTheDocument();
    // Correcting the value unblocks the add.
    await user.click(screen.getByRole("button", { name: "Back to editor" }));
    await user.clear(ratioInput);
    await user.type(ratioInput, "1.5");
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add variable" }));
    expect(screen.getByRole("button", { name: /variable_/ })).toBeInTheDocument();
  });

  it("disables manual preview while a field is invalid instead of previewing without the invalid text", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A variable with a numeric literal default, then a type
    // change that makes the same text invalid: the buffered
    // operations omit the visible invalid text, so a manual
    // preview would show a candidate that disagrees with what
    // the author sees.
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add variable" }));
    await user.selectOptions(screen.getByLabelText("Type"), "number");
    const defaultInput = screen.getByLabelText("Default (JSON literal)") as HTMLInputElement;
    await user.clear(defaultInput);
    await user.type(defaultInput, "1e-2");
    await user.selectOptions(screen.getByLabelText("Type"), "integer");
    expect(screen.getByText(/expected a safe integer/)).toBeInTheDocument();
    await openWorkTools(user);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(screen.getByRole("button", { name: "Unsaved edits" })).toBeDisabled();
    // Correcting the type after a view switch re-enables the same manual preview.
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: /variable.*\(integer\)/ }));
    expect(defaultInput).toHaveValue("1e-2");
    await user.selectOptions(screen.getByLabelText("Type"), "number");
    await openWorkTools(user);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(screen.getByRole("button", { name: "Unsaved edits" })).toBeEnabled();
  });

  it("preserves a typed numeric literal across edits to another field of the same resource", async () => {
    const user = userEvent.setup();
    const { calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Add a variable (auto-selected); switch its type to number and
    // type a literal default.
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add variable" }));
    await user.selectOptions(screen.getByLabelText("Type"), "number");
    const defaultInput = screen.getByLabelText("Default (JSON literal)") as HTMLInputElement;
    // The new variable starts with the empty-string default ("");
    // clear it before typing a numeric literal.
    await user.clear(defaultInput);
    await user.type(defaultInput, "1e-2");
    expect(defaultInput.value).toBe("1e-2");
    // Changing the type to integer makes the same text invalid
    // (1e-2 is not an integer) instead of silently keeping the old
    // value; the literal text itself survives the re-validation.
    await user.selectOptions(screen.getByLabelText("Type"), "integer");
    expect(screen.getByText(/expected a safe integer/)).toBeInTheDocument();
    expect(defaultInput.value).toBe("1e-2");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    // Back to number: the literal is valid again and the frozen
    // save carries it verbatim.
    await user.selectOptions(screen.getByLabelText("Type"), "number");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    const saveCalls = calls.filter(
      (c) => c.url.endsWith("/revisions") && c.method === "POST",
    );
    expect(saveCalls[saveCalls.length - 1].body).toContain('"default":1e-2');
  });

  it("shows every proposal status after reopen and lets a terminal proposal be previewed", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to revise the keeper",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Reject proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal rejected/)).toBeInTheDocument(),
    );
    // The rejected proposal stays listed (all statuses, not only
    // pending) and can be reopened and previewed.
    expect(screen.getByText(/prop_1.*rejected/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Review proposal/ }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: "Apply proposal" })).toBeDisabled();
    // Preview of the rejected candidate still works.
    await user.click(screen.getByRole("button", { name: "Preview candidate" }));
    await waitFor(() =>
      expect(screen.getByText("This proposal does not change a page. Open View changes to inspect its fields.")).toBeVisible(),
    );
  });

  it("previews a proposal-added page and a historical revision from its own definition", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Historical revision with a different opening and an extra page.
    const work = [...backend.works.values()][0];
    const head = work.revisions.find((r) => r.id === work.headRevisionId);
    if (!head) throw new Error("no head");
    const historical = {
      ...head,
      id: "rev_old",
      title: "Old Title",
      definition: {
        ...head.definition,
        opening: { characterId: "keeper", text: "An old welcome." },
        pages: {
          ...head.definition.pages,
          attic: {
            title: "The Attic",
            layout: { kind: "chat", characterId: "keeper" },
            elements: [],
          },
        },
      },
    };
    work.revisions.unshift(historical as FakeRevision);

    // Proposal that adds a new page.
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Preview candidate" }));
    await waitFor(() =>
      expect(
        screen.getByRole("option", { name: "The Shop" }),
      ).toBeInTheDocument(),
    );

    // Historical preview shows the old opening, not the current text.
    // Applying the proposal first advances the head, which reloads
    // the history list (it reloads on headRevisionId); the injected
    // historical revision then appears in the list.
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(screen.getByText(/Old Title/)).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Preview this revision" }),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Preview this revision" }));
    await waitFor(() =>
      expect(screen.getByText("An old welcome.")).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("option", { name: "The Attic" }),
    ).toBeInTheDocument();
    // The current-only text is not shown in the historical preview.
    expect(screen.queryByText("Welcome.")).not.toBeInTheDocument();
  });

  it("pages works with bounded load-more", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    // 25 works in the fake backend: the first page shows 20, the
    // rest arrive only after Load more.
    for (let i = 0; i < 25; i += 1) {
      const workId = `work_bulk_${i}`;
      backend.works.set(workId, {
        id: workId,
        headRevisionId: `rev_bulk_${i}`,
        revisions: [
          { id: `rev_bulk_${i}`, parentId: null, source: "create", title: `Bulk ${i}`, createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition(`Bulk ${i}`, "Mira", "A patient shopkeeper.", "Welcome.") },
        ],
        proposals: [],
      });
    }
    render(<Workbench />);
    await waitFor(() =>
      expect(
        screen.getByRole("option", { name: "Bulk 19" }),
      ).toBeInTheDocument(),
    );
    expect(
      screen.queryByRole("option", { name: "Bulk 24" }),
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Load more works" }));
    await waitFor(() =>
      expect(
        screen.getByRole("option", { name: "Bulk 24" }),
      ).toBeInTheDocument(),
    );
  });

  it("lets the author set a character avatar to a declared work-local asset key", async () => {
    const user = userEvent.setup();
    const { calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Declare a work-local asset key backed by the catalog asset
    // (the Add action auto-selects the new asset form).
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add asset" }));
    await user.selectOptions(screen.getByLabelText("Catalog asset"), "bookshop_v1");

    // The character avatar select lists the declared key, not the
    // catalog ID, and shows the resolved catalog metadata.
    await user.click(screen.getByRole("button", { name: "Mira" }));
    const avatarSelect = screen.getByLabelText("Avatar asset (optional)") as HTMLSelectElement;
    const keyOption = [...avatarSelect.options].find((o) =>
      o.text.includes("→ bookshop_v1"),
    );
    expect(keyOption).toBeDefined();
    expect(
      [...avatarSelect.options].some((o) => o.value === "bookshop_v1"),
    ).toBe(false);
    await user.selectOptions(avatarSelect, keyOption!.value);
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    const saveCalls = calls.filter(
      (c) => c.url.endsWith("/revisions") && c.method === "POST",
    );
    const body = JSON.parse(saveCalls[saveCalls.length - 1].body ?? "{}");
    const assetOp = body.operations.find((op: { op: string }) => op.op === "upsert_asset");
    expect(assetOp.asset.catalogId).toBe("bookshop_v1");
    const charOp = body.operations.find((op: { op: string }) => op.op === "upsert_character");
    expect(charOp.character.avatarAssetId).toBe(keyOption!.value);
    expect(charOp.character.avatarAssetId).not.toBe("bookshop_v1");
  });

  it("enters multiple worldbook keywords after a trailing comma", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // The Add action auto-selects the new entry form.
    await user.click(screen.getByRole("button", { name: "Add worldbook entry" }));
    const keywords = screen.getByLabelText("Keywords (comma-separated)");
    await user.type(keywords, "rain, thunder");
    // The trailing comma survives typing; blur parses both keywords.
    expect((keywords as HTMLInputElement).value).toBe("rain, thunder");
    await user.click(screen.getByLabelText("Content"));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
  });

  it("cancels a never-saved element addition instead of emitting a doomed remove", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // The Add action auto-selects the new element form.
    await user.click(screen.getByRole("button", { name: "Messages" }));
    await user.click(screen.getByRole("button", { name: "Add text to Messages" }));
    const textGuide = within(screen.getByRole("region", { name: "Add text" }));
    await user.type(textGuide.getByLabelText("Text"), "New text");
    await user.click(textGuide.getByRole("button", { name: "Add to draft" }));
    await user.click(screen.getByRole("button", { name: "Remove element" }));
    // The addition is cancelled outright: the buffer is clean again
    // and no remove_element op for a never-saved element exists.
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "text: New text" })).not.toBeInTheDocument();
  });

  it("converts a button to a hotspot keeping its action, and clears a rect without deleting the element", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Create an action (auto-selected) and a scene page (auto-selected).
    await openAdvanced(user);
    await user.click(screen.getByRole("button", { name: "Add action" }));
    await user.click(screen.getByRole("button", { name: "Add page or scene" }));
    await user.click(screen.getByRole("button", { name: "Add chat page" }));
    const chatGuide = within(screen.getByRole("region", { name: "Add chat page" }));
    await user.type(chatGuide.getByLabelText("Page title"), "New page");
    const character = chatGuide.getByLabelText("Character") as HTMLSelectElement;
    await user.selectOptions(character, character.options[1]);
    await user.click(chatGuide.getByRole("button", { name: "Add to draft" }));
    await user.selectOptions(screen.getByLabelText("Layout kind"), "scene");
    // Add the element to the named new page (not the initial chat page).
    await user.click(screen.getByRole("button", { name: "Add text to New page" }));
    const textGuide = within(screen.getByRole("region", { name: "Add text" }));
    await user.type(textGuide.getByLabelText("Text"), "New text");
    await user.click(textGuide.getByRole("button", { name: "Add to draft" }));
    await user.selectOptions(screen.getByLabelText("Element kind"), "button");
    await user.click(screen.getByRole("button", { name: "Remove rectangle" }));
    // The authored option still uses the existing opaque action identity.
    const actionId = (screen.getByLabelText("Action") as HTMLSelectElement).options[1]?.value ?? "";
    expect(actionId).toMatch(/^action_/);
    await user.selectOptions(screen.getByLabelText("Action"), actionId);
    // Give the button a rectangle, then remove it again.
    await user.click(screen.getByRole("button", { name: "Add rectangle" }));
    expect(screen.getByRole("button", { name: "Remove rectangle" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Remove rectangle" }));
    expect(screen.queryByRole("button", { name: "Remove rectangle" })).not.toBeInTheDocument();
    // Convert to a hotspot: the action survives the conversion.
    await user.selectOptions(screen.getByLabelText("Element kind"), "hotspot");
    const actionSelect = screen.getByLabelText("Action") as HTMLSelectElement;
    expect(actionSelect.value).toBe(actionId);
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
  });

  it.each(["creator", "play"] as const)(
    "retains the same %s creation after a committed response is lost and departure is cancelled",
    async (kind) => {
      const user = userEvent.setup();
      const { backend, calls } = setupBackend();
      const { rerender } = render(<Workbench />);
      await createWorkThroughUi(user);
      const url = kind === "creator" ? "/api/works/work_1/creator-sessions" : "/api/play-sessions";
      const original = backend.handle.bind(backend);
      let committed: Response | undefined;
      let originalBody: RequestInit["body"];
      backend.handle = async (requestUrl, init) => {
        if (requestUrl === url && init?.method === "POST") {
          if (committed && init.body === originalBody) return committed.clone();
          if (!committed) {
            const response = await original(requestUrl, init);
            committed = response.clone();
            originalBody = init.body;
            throw new TypeError("response lost after commit");
          }
        }
        return original(requestUrl, init);
      };
      const confirmation = vi.spyOn(window, "confirm").mockReturnValue(false);
      try {
        if (kind === "creator") {
          await user.type(screen.getByLabelText("Message to the creator"), "hello creator");
          await user.click(screen.getByRole("button", { name: "AI Create" }));
          await user.click(screen.getByRole("button", { name: "Send" }));
          await waitFor(() => expect(screen.getByRole("button", { name: "Retry the same message" })).toBeInTheDocument());
        } else {
          rerender(<SavedWorkEntry
            workId="work_1" revisionId={backend.works.get("work_1")!.headRevisionId}
            client={new LoreFrameClient()} navigation={createNavigation(window)} onCleanupFailed={vi.fn()} />);
          await user.click(await screen.findByRole("button", { name: "Start" }));
          await waitFor(() => expect(screen.getByRole("button", { name: "Retry the same request" })).toBeInTheDocument());
        }
        expect(kind === "creator" ? backend.sessionCounter : backend.playCounter).toBe(1);
        if (kind === "creator") {
          await openWorkTools(user);
          await user.click(screen.getByRole("button", { name: "New work" }));
          expect(screen.getByText("The Quiet Bookshop", { selector: ".studio-work-identity h2" })).toBeInTheDocument();
        } else {
          await user.click(screen.getByRole("button", { name: "Close play session" }));
          expect(screen.getByRole("button", { name: "Retry the same request" })).toBeInTheDocument();
        }
        expect(confirmation).toHaveBeenCalledWith(expect.stringContaining("idle expiry"));
        await user.click(screen.getByRole("button", {
          name: kind === "creator" ? "Retry the same message" : "Retry the same request",
        }));
        await waitFor(() => expect(screen.getByText(
          kind === "creator" ? "Sure, here is a thought." : /Play session play_1/
        )).toBeInTheDocument());
        if (kind === "play") {
          const player = screen.getByRole("region", { name: "Interactive player" });
          expect(await within(player).findByText("Welcome.", { exact: false })).toBeInTheDocument();
          expect(calls).toContainEqual(expect.objectContaining({
            url: "/api/play-sessions/play_1/feed", method: "GET",
          }));
        }
        const creates = calls.filter(c => c.url === url && c.method === "POST");
        expect(creates).toHaveLength(2);
        expect(creates[1]).toEqual(creates[0]);
        expect(kind === "creator" ? backend.sessionCounter : backend.playCounter).toBe(1);
      } finally {
        confirmation.mockRestore();
      }
    },
  );

  it.each(["creator", "play"] as const)(
    "requires explicit abandonment of an unknown %s creation",
    async (kind) => {
      const user = userEvent.setup();
      const { backend, calls } = setupBackend();
      const { rerender } = render(<Workbench />);
      await createWorkThroughUi(user);
      const url = kind === "creator" ? "/api/works/work_1/creator-sessions" : "/api/play-sessions";
      const original = backend.handle.bind(backend);
      backend.handle = async (requestUrl, init) => {
        const response = await original(requestUrl, init);
        if (requestUrl === url && init?.method === "POST") {
          throw new TypeError("response lost after commit");
        }
        return response;
      };
      const confirmation = vi.spyOn(window, "confirm").mockReturnValue(true);
      try {
        if (kind === "creator") {
          await user.type(screen.getByLabelText("Message to the creator"), "hello creator");
          await user.click(screen.getByRole("button", { name: "AI Create" }));
          await user.click(screen.getByRole("button", { name: "Send" }));
          await waitFor(() => expect(screen.getByRole("button", { name: "Retry the same message" })).toBeInTheDocument());
          await user.click(screen.getByRole("button", { name: "Discard lost request" }));
          expect(screen.queryByRole("button", { name: "Retry the same message" })).not.toBeInTheDocument();
        } else {
          rerender(<SavedWorkEntry
            workId="work_1" revisionId={backend.works.get("work_1")!.headRevisionId}
            client={new LoreFrameClient()} navigation={createNavigation(window)} onCleanupFailed={vi.fn()} />);
          await user.click(await screen.findByRole("button", { name: "Start" }));
          await waitFor(() => expect(screen.getByRole("button", { name: "Retry the same request" })).toBeInTheDocument());
          await user.click(screen.getByRole("button", { name: "Close play session" }));
          expect(screen.queryByText("Play entry")).not.toBeInTheDocument();
        }
        expect(confirmation).toHaveBeenCalledWith(expect.stringContaining("idle expiry"));
        expect(calls.filter(c => c.url === url && c.method === "POST")).toHaveLength(1);
        expect(kind === "creator" ? backend.sessionCounter : backend.playCounter).toBe(1);
        expect(backend.closedCreatorSessions).toHaveLength(0);
        expect(backend.closedPlaySessions).toHaveLength(0);
      } finally {
        confirmation.mockRestore();
      }
    },
  );

  it("closes a known play session that arrives after confirmed pending departure", async () => {
    const user = userEvent.setup();
    const { backend, holdNextResponse } = setupBackend();
    const { rerender } = render(<Workbench />);
    await createWorkThroughUi(user);
    rerender(<SavedWorkEntry
      workId="work_1" revisionId={backend.works.get("work_1")!.headRevisionId}
      client={new LoreFrameClient()} navigation={createNavigation(window)} onCleanupFailed={vi.fn()} />);
    const held = holdNextResponse("POST", "/api/play-sessions");
    const confirmation = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
      await user.click(await screen.findByRole("button", { name: "Start" }));
      await held.requested;
      await user.click(screen.getByRole("button", { name: "Close play session" }));
      expect(confirmation).toHaveBeenCalledWith(expect.stringContaining("idle expiry"));
      expect(screen.queryByText("Play entry")).not.toBeInTheDocument();
      await act(async () => {
        held.release();
        await held.returned;
      });
      await waitFor(() => expect(backend.closedPlaySessions).toEqual(["play_1"]));
    } finally {
      held.release();
      confirmation.mockRestore();
    }
  });

  it("creates exactly one play session under StrictMode", async () => {
    const { backend } = setupBackend();
    const workId = "work_1";
    backend.works.set(workId, {
      id: workId,
      headRevisionId: "rev_1",
      revisions: [
        { id: "rev_1", parentId: null, source: "create", title: "The Quiet Bookshop", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("The Quiet Bookshop", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    const { LoreFrameClient } = await import("../api");
    const client = new LoreFrameClient(
      (input: RequestInfo | URL, init?: RequestInit) =>
        backend.handle(String(input), init),
    );
    render(
      <StrictMode>
        <PlayEntry client={client} workId={workId} revisionId="rev_1" onClose={() => undefined} onCleanupFailed={() => undefined} />
      </StrictMode>,
    );
    await waitFor(() =>
      expect(screen.getByText(/Play session play_1/)).toBeInTheDocument(),
    );
    // StrictMode replays the mount effect in development; the
    // entry must still create exactly one session.
    expect(backend.playCounter).toBe(1);
  });

  it("preserves a dirty buffer across theme switching", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "Dirty Title");

    await user.selectOptions(screen.getByLabelText("Appearance:"), "dark");
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "Dirty Title",
    );
    expect(screen.getByText("● Unsaved edits")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Appearance:"), "light");
    expect(document.documentElement.getAttribute("data-theme")).toBe("light");
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "Dirty Title",
    );
  });

  it("runs the assistant proposal flow and applies the proposal", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to revise the keeper",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    expect(screen.getAllByText(/persona/).length).toBeGreaterThan(0);

    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
  });

  it("does not offer save-and-apply for a dirty proposal approval", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to revise the keeper",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );

    // A dirty edit blocks a bare apply. Saving first would advance
    // the head past the proposal's base, so the server would reject
    // the apply as stale (and mark the proposal conflicted): the
    // dialog must not offer "Save and continue" at all.
    await user.click(screen.getByRole("button", { name: "Title" }));
    await user.type(screen.getByLabelText("Title"), ", Revised");
    expect(screen.getByText("● Unsaved edits")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(
        screen.getByRole("alertdialog", { name: "Unsaved edits" }),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByText(/saving first would make this proposal stale/),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Save and continue" }),
    ).not.toBeInTheDocument();
    // Discard and continue applies against the pinned base; the
    // dirty edit is gone and the proposal is applied.
    await user.click(screen.getByRole("button", { name: "Discard and continue" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
  });

  it("reports no_valid_candidate as a 422 diagnostic, not an answer", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "no valid please",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/No valid candidate/)).toBeInTheDocument(),
    );
    expect(screen.queryByText("Proposal review")).not.toBeInTheDocument();
  });

  it("restores a historical revision as a new head", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "Second Revision");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );

    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Restore as new head" }));
    await waitFor(() =>
      expect(screen.getByText(/Restored as new head revision/)).toBeInTheDocument(),
    );
  });

  it("links to the selected saved revision without creating a session or opening an inline player", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    const pinned = backend.works.get("work_1")!.headRevisionId;
    const href = `/play/work_1?revision=${pinned}`;
    expect(screen.getByRole("link", { name: /Play saved/ })).toHaveAttribute("href", href);
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getByRole("button", { name: "Inspect" }));
    const historical = await screen.findByRole("link", { name: /Play this revision/ });
    expect(historical).toHaveAttribute("href", href);
    expect(historical).toHaveAttribute("target", "_blank");
    expect(historical).toHaveAttribute("rel", "noopener");
    expect(calls.filter(c => c.url === "/api/play-sessions" && c.method === "POST")).toHaveLength(0);
    expect(screen.queryByRole("region", { name: "Interactive player" })).not.toBeInTheDocument();
  });

  it("freezes editing while an apply is pending instead of letting edits land on the old head", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Select the chat page so the title form is shown, then get a
    // proposal to apply.
    await user.click(screen.getByRole("button", { name: "Title" }));
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    // Delay the apply: while it is pending, the edit form and the
    // save must be frozen, so no edit can be authored against the
    // old head that the apply is about to replace.
    backend.delaysByUrl.set("POST /api/proposals/", 300);
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    expect(screen.getByLabelText("Title")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    // The gate clears with the mutation: editing works again and
    // the buffer is still clean (nothing was authored mid-apply).
    expect(screen.getByLabelText("Title")).toBeEnabled();
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
  });

  it("does not run the dirty continuation when the head advanced during the save", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A dirty buffer, then a work switch guarded by save-and-continue.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    // Delay the head refresh so another client can advance the
    // head between the commit and the read.
    backend.delaysByUrl.set("GET /api/works/work_1", 300);
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByRole("alertdialog")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Save and continue" }));
    // Wait for the save commit to land, then advance the head
    // before the delayed refresh reads it.
    await waitFor(() =>
      expect(
        calls.some((c) => c.url.endsWith("/revisions") && c.method === "POST"),
      ).toBe(true),
    );
    const work = backend.works.get("work_1");
    const head = work?.revisions.find((r) => r.id === work.headRevisionId);
    if (work && head) {
      work.revisions.push({
        id: "rev_adv",
        parentId: head.id,
        source: "create",
        title: head.title,
        createdAt: "2026-12-05T00:00:00Z",
        definition: head.definition,
      });
      work.headRevisionId = "rev_adv";
    }
    await waitFor(() =>
      expect(screen.getByText(/did not run/)).toBeInTheDocument(),
    );
    // The switch never ran: the author is still on the first work
    // (with the saved, revised title), and can reload the head
    // and retry the switch explicitly.
    expect(screen.getByText("The Quiet Bookshop, Revised", { selector: "h2" })).toBeInTheDocument();
    expect(
      (screen.getByLabelText(/Work:/) as HTMLSelectElement).value,
    ).toBe("work_1");
  });

  it("closes the guard dialog when save-and-continue starts, so the continuation runs exactly once", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A dirty buffer, then a creator send guarded by save-and-continue.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    // Delay the save so the dialog would still be open if it were
    // not closed when the save starts.
    backend.delaysByUrl.set("POST /api/works/work_1/revisions", 300);
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByRole("alertdialog")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Save and continue" }));
    // The dialog is gone while the save is still in flight: no
    // second guard action can run the continuation again.
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    const messageCalls = calls.filter(
      (c) => c.url.includes("/creator-sessions/") && c.url.endsWith("/messages"),
    );
    expect(messageCalls).toHaveLength(1);
  });

  it("freezes editing while a head reload is pending", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // An edit, then another client advances the head, then a save
    // that fails as stale: the reload button appears.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    const work = backend.works.get("work_1");
    const head = work?.revisions.find((r) => r.id === work.headRevisionId);
    if (work && head) {
      work.revisions.push({
        id: "rev_adv",
        parentId: head.id,
        source: "create",
        title: head.title,
        createdAt: "2026-12-05T00:00:00Z",
        definition: head.definition,
      });
      work.headRevisionId = "rev_adv";
    }
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /Reload head/ })).toBeInTheDocument(),
    );
    // Delay the reload read: while it is pending, the edit form
    // must be frozen, so no edit can start against the head being
    // read.
    backend.delaysByUrl.set("GET /api/works/work_1", 300);
    await user.click(screen.getByRole("button", { name: /Reload head/ }));
    expect(screen.getByLabelText("Title")).toBeDisabled();
    await waitFor(() =>
      expect(screen.getByText(/The current head is rev_adv/)).toBeInTheDocument(),
    );
    expect(screen.getByLabelText("Title")).toBeEnabled();
  });

  it("does not reopen a proposal in a new session from a delayed creator send (A-B-A)", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Delay the creator message: switch A -> B -> A while it is
    // in flight. The late proposal-saved callback belongs to the
    // superseded A session and must be ignored by the new one.
    backend.delaysByUrl.set("POST /api/creator-sessions/", 300);
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), "work_1");
    await waitFor(() =>
      expect(screen.getByText("The Quiet Bookshop", { selector: "h2" })).toBeInTheDocument(),
    );
    // Wait out the delayed message response: no proposal review
    // may open in the new A session.
    await new Promise((resolve) => setTimeout(resolve, 500));
    expect(screen.queryByText("Proposal review")).not.toBeInTheDocument();
    expect(screen.queryByText(/prop_1.*pending/)).not.toBeInTheDocument();
  });

  it("does not let a work switch start while a restore is pending", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A second revision, so the first one is historical.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    // Delay the restore: while it is pending, the work switch
    // that would let a late restored callback land in a new
    // session is frozen by the mutation gate, so the A -> B -> A
    // interleaving cannot start at all.
    backend.delaysByUrl.set("POST /api/works/work_1/restore", 300);
    await user.click(screen.getByRole("button", { name: "Restore as new head" }));
    expect(screen.getByLabelText(/Work:/)).toBeDisabled();
    await openWorkTools(user);
    expect(screen.getByRole("button", { name: "New work" })).toBeDisabled();
    await waitFor(() =>
      expect(screen.getByText(/Restored as new head revision/)).toBeInTheDocument(),
    );
    // The gate clears with the mutation: switching works again.
    expect(screen.getByLabelText(/Work:/)).toBeEnabled();
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
  });

  it("keeps a lost apply bound to its proposal: opening another proposal is blocked until retry or abandon", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Two proposals: prop_1 and prop_2.
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/prop_2 — base .* — pending/)).toBeInTheDocument(),
    );
    // Open prop_1 and lose its apply response.
    await user.click(within(screen.getByTestId("proposal-prop_1")).getByRole("button", { name: /Review proposal/ }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument(),
    );
    backend.applyTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved apply for proposal prop_1/),
      ).toBeInTheDocument(),
    );
    // The unresolved action stays owned by the workbench: leaving
    // the panel or opening another proposal is blocked, so the only
    // retry handle cannot be unmounted away.
    expect(
      screen.getByRole("button", { name: "Collapse review" }),
    ).toBeDisabled();
    expect(
      within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }),
    ).toBeDisabled();
    expect(
      screen.getByRole("button", { name: /Retry the same apply/ }),
    ).toBeInTheDocument();
    // Prop_1 is still the selected proposal and its identity is
    // preserved; retrying from the workbench notice replays the
    // exact frozen request and the apply lands.
    expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: /Retry the same apply/ }),
    );
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    // Navigation opens again: prop_2 can be reviewed now.
    expect(
      within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }),
    ).toBeEnabled();
    await user.click(within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal prop_2 — status/)).toBeInTheDocument(),
    );
    const applyCalls = calls.filter(
      (c) =>
        c.url.includes("/api/proposals/") &&
        c.url.endsWith("/apply") &&
        c.method === "POST",
    );
    expect(applyCalls).toHaveLength(2);
  });

  it("does not let a delayed P1 refetch replace P2", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Two proposals: prop_1 and prop_2.
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText(/prop_2 — base .* — pending/)).toBeInTheDocument(),
    );
    await user.click(within(screen.getByTestId("proposal-prop_1")).getByRole("button", { name: /Review proposal/ }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument(),
    );
    // Delay the authoritative refetch that reconciles a lost
    // apply: while it is in flight the panel is still the
    // selected one, and leaving it is blocked.
    backend.delaysByUrl.set("GET /api/proposals/prop_1", 300);
    backend.applyTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    expect(
      screen.getByRole("button", { name: "Collapse review" }),
    ).toBeDisabled();
    expect(
      within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }),
    ).toBeDisabled();
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved apply for proposal prop_1/),
      ).toBeInTheDocument(),
    );
    // The late refetch resolved into the still-selected P1 panel;
    // P2 was never selected and the retry handle is intact.
    expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument();
    expect(
      within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }),
    ).toBeDisabled();
    expect(
      screen.getByRole("button", { name: /Retry the same apply/ }),
    ).toBeInTheDocument();
  });

  it.each(["manual", "creator"] as const)(
    "keeps the unresolved proposal owner when an earlier %s selection returns late",
    async (selectionSource) => {
      const user = userEvent.setup();
      const { backend, calls, holdNextRead } = setupBackend();
      render(<Workbench />);
      await createWorkThroughUi(user);
      const propose = async () => {
        await user.type(
          screen.getByLabelText("Message to the creator"),
          "please make a proposal to add a new page",
        );
        await user.click(screen.getByRole("button", { name: "AI Create" }));
        await user.click(screen.getByRole("button", { name: "Send" }));
      };
      await propose();
      await waitFor(() =>
        expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument(),
      );

      if (selectionSource === "manual") {
        await propose();
        await screen.findByTestId("proposal-prop_2");
        await user.click(within(screen.getByTestId("proposal-prop_1")).getByRole("button", { name: /Review proposal/ }));
        await waitFor(() =>
          expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument(),
        );
      }

      const held = selectionSource === "manual" ? holdNextRead("/api/proposals/prop_2") : null;
      try {
        if (selectionSource === "manual") {
          await user.click(within(screen.getByTestId("proposal-prop_2")).getByRole("button", { name: /Review proposal/ }));
          await held!.requested;
        } else {
          await propose();
          await screen.findByTestId("proposal-prop_2");
          expect(calls.some(call => call.url === "/api/proposals/prop_2")).toBe(false);
        }
        expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument();

        backend.applyTransportFailures = 1;
        await user.click(screen.getByRole("button", { name: "AI Create" }));
        await user.click(screen.getByRole("button", { name: "Apply proposal" }));
        await waitFor(() =>
          expect(screen.getByText(/Unresolved apply for proposal prop_1/)).toBeInTheDocument(),
        );

        // The earlier P2 read is now stale, despite being the most recent
        // selection request before P1 acquired the exclusive token.
        await act(async () => {
          held?.release();
          await held?.returned;
        });
        expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument();
        expect(screen.queryByText(/Proposal prop_2 — status/)).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: /Retry the same apply/ }));
        await waitFor(() =>
          expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
        );
        expect(screen.queryByText(/Unresolved apply for proposal/)).not.toBeInTheDocument();
        const decisions = calls.filter(
          (c) => c.method === "POST" && /\/api\/proposals\/[^/]+\/(apply|reject)$/.test(c.url),
        );
        expect(decisions).toHaveLength(2);
        expect(decisions[0].url).toBe("/api/proposals/prop_1/apply");
        expect(decisions[1]).toEqual(decisions[0]);
      } finally {
        held?.release();
      }
    },
  );

  it("invalidates a pending proposal selection when returning to the list", async () => {
    const user = userEvent.setup();
    const { holdNextRead } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    for (const id of ["prop_1", "prop_2"]) {
      await user.type(
        screen.getByLabelText("Message to the creator"),
        "please make a proposal to add a new page",
      );
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      await user.click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() =>
        expect(screen.getByTestId("proposal-" + id)).toBeInTheDocument(),
      );
    }
    await screen.findByText(/Proposal prop_1 — status/);
    const held = holdNextRead("/api/proposals/prop_1");
    try {
      await user.click(within(screen.getByTestId("proposal-prop_1")).getByRole("button", { name: /Review proposal/ }));
      await held.requested;
      await user.click(screen.getByRole("button", { name: "Collapse review" }));
      expect(screen.queryByText("Proposal review")).not.toBeInTheDocument();
      await act(async () => {
        held.release();
        await held.returned;
      });
      expect(screen.queryByText("Proposal review")).not.toBeInTheDocument();
      // The fence does not block a subsequent explicit selection.
      await user.click(within(screen.getByTestId("proposal-prop_1")).getByRole("button", { name: /Review proposal/ }));
      await waitFor(() =>
        expect(screen.getByText(/Proposal prop_1 — status/)).toBeInTheDocument(),
      );
    } finally {
      held.release();
    }
  });

  it("retries a lost reject with the same frozen request", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    // Lose the reject response: the panel reconciles against the
    // authoritative proposal (still pending) and keeps the exact
    // frozen request for an explicit retry.
    backend.applyTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "Reject proposal" }));
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Retry the same reject/ }),
      ).toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: "Reject proposal" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: /Retry the same reject/ }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal rejected/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/prop_1 — base .* — rejected/)).toBeInTheDocument();
  });

  it("does not reopen a created work after navigating away during creation", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: "Continue editing" })).toHaveLength(1),
    );

    // Delay the create, then navigate to the existing work while
    // it is in flight: the late create must not reopen its work.
    backend.delaysByUrl.set("POST /api/works", 300);
    await openWorkTools(user);
    await user.click(screen.getByRole("button", { name: "New work" }));
    await user.type(screen.getByLabelText("Title"), "The Quiet Bookshop");
    await user.type(screen.getByLabelText("Character name"), "Mira");
    await user.type(
      screen.getByLabelText("Character persona"),
      "A patient shopkeeper.",
    );
    await user.type(screen.getByLabelText("Opening text"), "Welcome.");
    await user.click(screen.getByRole("button", { name: "Create work" }));
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
    await new Promise((resolve) => setTimeout(resolve, 500));
    expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument();
    expect(screen.queryByText("The Quiet Bookshop", { selector: "h2" })).not.toBeInTheDocument();
  });

  it("does not dispatch a creator message after a delayed creation resolves on a switched-away panel", async () => {
    const user = userEvent.setup();
    const { backend, calls, holdNextResponse } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    // Delay the creator session creation: switch works while it
    // is in flight. The creation resolves on an unmounted panel,
    // so it must not proceed to dispatch its message; the
    // unmount cleanup closes the just-created session instead.
    const held = holdNextResponse("POST", "/api/works/work_1/creator-sessions");
    const confirmation = vi.spyOn(window, "confirm").mockReturnValue(false);
    try {
      await user.type(
        screen.getByLabelText("Message to the creator"),
        "please make a proposal to add a new page",
      );
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      await user.click(screen.getByRole("button", { name: "Send" }));
      await held.requested;
      await openWorkTools(user);
      await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
      expect(confirmation).toHaveBeenCalledWith(expect.stringContaining("idle expiry"));
      expect(screen.getByRole("heading", { name: "The Quiet Bookshop" })).toBeInTheDocument();
      confirmation.mockReturnValue(true);
      await openWorkTools(user);
      await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
      await waitFor(() =>
        expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
      );
      await act(async () => {
        held.release();
        await held.returned;
      });
      await waitFor(() =>
        expect(backend.closedCreatorSessions).toHaveLength(1),
      );
      expect(calls.filter(c =>
        c.url.includes("/creator-sessions/") && c.url.endsWith("/messages")
      )).toHaveLength(0);
      expect(screen.queryByText("Proposal review")).not.toBeInTheDocument();
    } finally {
      held.release();
      confirmation.mockRestore();
    }
  });

  it("surfaces a failed session close on work switch with a retry handle", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "hello creator",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    // The unmount close fails: the failure must surface with the
    // session id and a retry, not be swallowed.
    backend.closeCreatorFailures = 1;
    await openWorkTools(user);
    await user.selectOptions(screen.getByLabelText(/Work:/), workBId);
    await waitFor(() =>
      expect(screen.getByText("Second Work", { selector: "h2" })).toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(
        screen.getByText(/Could not close the creator session creator_1/),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Retry close" }),
    ).toBeInTheDocument();
    // The bounded retry succeeds and clears the notice.
    await user.click(screen.getByRole("button", { name: "Retry close" }));
    await waitFor(() =>
      expect(
        screen.queryByText(/Could not close the creator session/),
      ).not.toBeInTheDocument(),
    );
    expect(backend.closedCreatorSessions).toEqual(["creator_1"]);
  });

  it("disables Send while a new conversation is closing the old session", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "hello creator",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Sure, here is a thought.")).toBeInTheDocument(),
    );
    // A second message is typed but not sent; the close of the
    // old session is delayed, so Send must stay disabled until
    // the new conversation is ready.
    await user.type(
      screen.getByLabelText("Message to the creator"),
      "a second thought",
    );
    backend.delaysByUrl.set("DELETE /api/creator-sessions/", 300);
    await user.click(screen.getByRole("button", { name: "New conversation" }));
    expect(
      screen.getByRole("button", { name: "Waiting for the creator…" }),
    ).toBeDisabled();
    await waitFor(() =>
      expect(screen.getByText(/Starting a new creator conversation/)).toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: "Send" })).toBeEnabled();
  });

  it("does not start a restore while an apply is pending", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await saveSecondRevisionAndPropose(user);

    // Delay the apply: while it is pending, a restore from
    // History must not start — the counter used to let both
    // POSTs run on a clean work.
    backend.delaysByUrl.set("POST /api/proposals/", 300);
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Restore as new head" }),
    ).toBeDisabled();
    await waitFor(() =>
      expect(
        screen.getByText(/Proposal applied as revision rev_3/),
      ).toBeInTheDocument(),
    );
    // No restore request ever started, and the head is the
    // applied revision, not a restored one.
    expect(
      calls.filter((c) => c.url.endsWith("/restore") && c.method === "POST"),
    ).toHaveLength(0);
    expect(
      screen.getByText("The Quiet Bookshop, Revised", { selector: "h2" }),
    ).toBeInTheDocument();
  });

  it("does not start an apply while a restore is pending", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await saveSecondRevisionAndPropose(user);

    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    // Delay the restore: while it is pending, the proposal apply
    // must not start — the counter used to let both POSTs run.
    backend.delaysByUrl.set("POST /api/works/work_1/restore", 300);
    await user.click(
      screen.getByRole("button", { name: "Restore as new head" }),
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    expect(
      screen.getByRole("button", { name: "Apply proposal" }),
    ).toBeDisabled();
    await waitFor(() =>
      expect(
        screen.getByText(/Restored as new head revision rev_3/),
      ).toBeInTheDocument(),
    );
    // No apply request ever started, and the head is the restored
    // revision (the first revision's title), not an applied one.
    expect(
      calls.filter(
        (c) =>
          c.url.includes("/api/proposals/") &&
          c.url.endsWith("/apply") &&
          c.method === "POST",
      ),
    ).toHaveLength(0);
    expect(
      screen.getByText("The Quiet Bookshop", { selector: "h2" }),
    ).toBeInTheDocument();
  });

  it("does not start a restore while a lost apply is unresolved", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await saveSecondRevisionAndPropose(user);

    // Lose the apply response: the workbench owns the unresolved
    // action now; a restore is a conflicting head mutation and
    // must not start until the apply is retried or abandoned.
    backend.applyTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved apply for proposal prop_1/),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Restore as new head" }),
    ).toBeDisabled();
    expect(screen.getByLabelText(/Work:/)).toBeDisabled();
    // Retry the apply from the workbench notice: exactly one more
    // apply, which lands; only then may the restore start.
    await user.click(
      screen.getByRole("button", { name: /Retry the same apply/ }),
    );
    await waitFor(() =>
      expect(
        screen.getByText(/Proposal applied as revision rev_3/),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Restore as new head" }),
    ).toBeEnabled();
    await user.click(
      screen.getByRole("button", { name: "Restore as new head" }),
    );
    await waitFor(() =>
      expect(
        screen.getByText(/Restored as new head revision rev_4/),
      ).toBeInTheDocument(),
    );
    const applyCalls = () =>
      calls.filter(
        (c) =>
          c.url.includes("/api/proposals/") &&
          c.url.endsWith("/apply") &&
          c.method === "POST",
      );
    expect(applyCalls()).toHaveLength(2);
    expect(
      calls.filter((c) => c.url.endsWith("/restore") && c.method === "POST"),
    ).toHaveLength(1);
  });

  it("holds exclusive admission through the authoritative post-apply read", async () => {
    const user = userEvent.setup();
    const { backend, calls, holdNextRead } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await saveSecondRevisionAndPropose(user);
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Restore as new head" })).toBeEnabled(),
    );
    const held = holdNextRead("/api/works/work_1");
    try {
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      await user.click(screen.getByRole("button", { name: "Apply proposal" }));
      await held.requested;
      // The POST has committed but its authoritative read has not returned.
      expect(backend.works.get("work_1")?.headRevisionId).toBe("rev_3");
      expect(screen.getByLabelText("Title")).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Versions" }));
      expect(screen.getByRole("button", { name: "Restore as new head" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Restore as new head" }));
      expect(calls.filter(c => c.method === "POST" && c.url.endsWith("/restore"))).toHaveLength(0);
      await act(async () => {
        held.release();
        await held.returned;
      });
      await waitFor(() =>
        expect(screen.getByText(/Proposal applied as revision rev_3/)).toBeInTheDocument(),
      );
      expect(screen.getByLabelText("Title")).toBeEnabled();
    } finally {
      held.release();
    }
  });

  it.each(["save", "apply", "restore"] as const)(
    "blocks stale-head actions after %s commits but head refresh fails",
    async (operation) => {
      const user = userEvent.setup();
      const { backend, calls } = setupBackend();
      render(<Workbench />);
      await createWorkThroughUi(user);
      await saveSecondRevisionAndPropose(user);
      await user.click(screen.getByRole("button", { name: "Versions" }));
      await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Restore as new head" })).toBeEnabled(),
      );
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      await user.type(screen.getByLabelText("Message to the creator"), "another message");
      if (operation === "save") {
        await user.click(screen.getByRole("button", { name: "Title" }));
        await user.type(screen.getByLabelText("Title"), ", updated again");
      }
      if (operation === "restore") await user.click(screen.getByRole("button", { name: "Versions" }));
      backend.workReadFailures = 1;
      const action = operation === "save" ? "Save" :
        operation === "apply" ? "Apply proposal" : "Restore as new head";
      await user.click(screen.getByRole("button", { name: action }));
      await waitFor(() =>
        expect(screen.getByText(/Head sync required/)).toBeInTheDocument(),
      );
      expect(backend.works.get("work_1")?.headRevisionId).toBe("rev_3");
      if (operation !== "restore") await user.click(screen.getByRole("button", { name: "Versions" }));
      await user.click(screen.getByText("Revision details", { exact: true }));
      expect(screen.getByText(/Last loaded revision rev_2/)).toBeVisible();
      expect(screen.getByLabelText("Title")).toBeDisabled();
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Versions" }));
      expect(screen.getByRole("button", { name: "Restore as new head" })).toBeDisabled();
      const posts = calls.filter(c => c.method === "POST" && !c.url.endsWith("/preview")).length;
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      await user.click(screen.getByRole("button", { name: "Send" }));
      await user.click(screen.getByRole("button", { name: "Versions" }));
      await user.click(screen.getByRole("button", { name: "Restore as new head" }));
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      expect(calls.filter(c => c.method === "POST" && !c.url.endsWith("/preview"))).toHaveLength(posts);

      backend.workReadFailures = 1;
      await user.click(screen.getByRole("button", { name: /Reload head/ }));
      await waitFor(() =>
        expect(screen.getByRole("button", { name: /Reload head/ })).toBeEnabled(),
      );
      expect(screen.getByText(/Head sync required/)).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: /Reload head/ }));
      await waitFor(() =>
        expect(screen.queryByText(/Head sync required/)).not.toBeInTheDocument(),
      );
      expect(screen.queryByText("Revision details")).not.toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Versions" }));
      await user.click(screen.getByText("Revision details", { exact: true }));
      expect(screen.getByText(/Head revision rev_3/)).toBeVisible();
      await user.click(screen.getByRole("button", { name: "AI Create" }));
      expect(screen.queryByText(/Committed revision .* is saved/)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /Reload head/ })).not.toBeInTheDocument();
      expect(screen.getByLabelText("Title")).toBeEnabled();
      expect(screen.getByRole("button", { name: "Send" })).toBeEnabled();
    },
  );

  it("cancels a local element against its pinned base after head advances", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await user.click(screen.getByRole("button", { name: "Messages" }));
    await user.click(screen.getByRole("button", { name: "Add text to Messages" }));
    const textGuide = within(screen.getByRole("region", { name: "Add text" }));
    await user.type(textGuide.getByLabelText("Text"), "New text");
    await user.click(textGuide.getByRole("button", { name: "Add to draft" }));
    const id = await waitFor(() => {
      const preview = calls.find(call => call.url.endsWith("/preview") &&
        JSON.parse(call.body ?? "{}").source?.kind === "manual");
      const body = JSON.parse(preview?.body ?? "{}") as { source?: { operations?: Operation[] } };
      const elementId = body.source?.operations?.find(op => op.op === "upsert_element")?.element?.id;
      expect(elementId).toMatch(/^element_/);
      return elementId!;
    });
    const work = backend.works.get("work_1");
    const original = work?.revisions.find(r => r.id === work.headRevisionId);
    if (!work || !original) throw new Error("missing work");
    const definition = {
      ...original.definition,
      pages: {
        ...original.definition.pages,
        chat: {
          ...original.definition.pages.chat,
          elements: [...original.definition.pages.chat.elements,
            { id, kind: "text" as const, text: "External element" }],
        },
      },
    };
    work.revisions.push({ ...original, id: "rev_external", parentId: original.id, definition });
    work.headRevisionId = "rev_external";
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.getByText(/Stale base/)).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: /Reload head/ }));
    await waitFor(() => expect(screen.getByText(/The current head is rev_external/)).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    // The element was absent in the original base, even though the new
    // authoritative head has an element with that ID. Cancel, don't remove.
    await user.click(screen.getByRole("button", { name: "Remove element" }));
    expect(screen.queryByText("● Unsaved edits")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "text: External element" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Title" }));
    await user.type(screen.getByLabelText("Title"), ", new draft");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.getByText(/Saved as revision/)).toBeInTheDocument());
    const saves = calls.filter(c => c.method === "POST" && c.url.endsWith("/revisions"));
    const body = JSON.parse(saves[saves.length - 1].body ?? "{}");
    expect(body.baseRevisionId).toBe("rev_external");
    expect(body.operations.map((op: Operation) => op.op)).toEqual(["set_title"]);
  });

  it("blocks restore and apply while a lost save is unresolved, then retries the save", async () => {
    const user = userEvent.setup();
    const { backend } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);
    await saveSecondRevisionAndPropose(user);

    // Lose the save response: the workbench owns the unresolved
    // save, and no other head mutation may start meanwhile.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Twice Revised");
    backend.saveTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved save for work work_1/),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByRole("button", { name: "Restore as new head" }),
    ).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    expect(screen.getByRole("button", { name: "Apply proposal" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    // Retry the same save from the workbench notice: it lands, the
    // buffer clears, and the other actions are available again.
    await user.click(
      screen.getByRole("button", { name: "Retry the same save" }),
    );
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Versions" }));
    expect(
      screen.getByRole("button", { name: "Restore as new head" }),
    ).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    expect(screen.getByRole("button", { name: "Apply proposal" })).toBeEnabled();
  });

  it("retries a lost restore with the exact frozen request and blocks switching meanwhile", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    const workBId = "work_2";
    backend.works.set(workBId, {
      id: workBId,
      headRevisionId: "rev_b1",
      revisions: [
        { id: "rev_b1", parentId: null, source: "create", title: "Second Work", createdAt: "2026-12-05T00:00:00Z", definition: chatDefinition("Second Work", "Mira", "A patient shopkeeper.", "Welcome.") },
      ],
      proposals: [],
    });
    render(<Workbench />);
    await createWorkThroughUi(user);

    // A second revision, so the first one is historical; then a
    // dirty edit that the restore guard must resolve first.
    await user.click(screen.getByRole("button", { name: "Title" }));
    const titleInput = screen.getByLabelText("Title") as HTMLInputElement;
    await user.clear(titleInput);
    await user.type(titleInput, "The Quiet Bookshop, Revised");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(screen.getByText(/Saved as revision rev_/)).toBeInTheDocument(),
    );
    // The title input remounts on save, so re-query it: typing
    // into the pre-save element would hit a detached node.
    await user.type(screen.getByLabelText("Title"), ", edited again");
    await user.click(screen.getByRole("button", { name: "Versions" }));
    await user.click(screen.getAllByRole("button", { name: "Inspect" })[0]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Restore as new head" }),
      ).toBeInTheDocument(),
    );
    backend.restoreTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "Restore as new head" }));
    await waitFor(() =>
      expect(screen.getByRole("alertdialog")).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Discard and continue" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved restore of rev_1/),
      ).toBeInTheDocument(),
    );
    // The work cannot be switched away and no edit can start
    // while the restore is unresolved; the dirty buffer is gone
    // (the guard discarded it) and the form shows the saved head.
    expect(screen.getByLabelText(/Work:/)).toBeDisabled();
    expect(screen.getByLabelText("Title")).toBeDisabled();
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "The Quiet Bookshop, Revised",
    );
    // Retry from the workbench notice replays the exact frozen
    // request: same URL, body and request id.
    await user.click(
      screen.getByRole("button", { name: /Retry the same restore/ }),
    );
    await waitFor(() =>
      expect(
        screen.getByText(/Restored as new head revision rev_3/),
      ).toBeInTheDocument(),
    );
    const restoreCalls = calls.filter(
      (c) => c.url.endsWith("/restore") && c.method === "POST",
    );
    expect(restoreCalls).toHaveLength(2);
    expect(restoreCalls[1].body).toBe(restoreCalls[0].body);
    expect(screen.getByText("The Quiet Bookshop", { selector: "h2" })).toBeInTheDocument();
  });

  it("abandons a lost apply explicitly: head writes stay blocked until the head is reloaded", async () => {
    const user = userEvent.setup();
    const { backend, calls } = setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.type(
      screen.getByLabelText("Message to the creator"),
      "please make a proposal to add a new page",
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    backend.applyTransportFailures = 1;
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(
        screen.getByText(/Unresolved apply for proposal prop_1/),
      ).toBeInTheDocument(),
    );
    // Explicit abandonment is not a rollback: the notice warns
    // the server may have committed, and the workbench moves to
    // sync-required instead of pretending nothing happened.
    await user.click(screen.getByRole("button", { name: "Abandon" }));
    await user.click(screen.getByRole("button", { name: "Confirm abandon" }));
    await waitFor(() =>
      expect(screen.getByText(/Head sync required/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/The server may have committed it/)).toBeInTheDocument();
    // No new head write may start until the head is reloaded.
    expect(screen.getByRole("button", { name: "Apply proposal" })).toBeDisabled();
    // Reloading the authoritative head clears the marker; the
    // proposal is still pending (the lost apply never reached the
    // server), so it can be applied with a fresh request.
    await user.click(screen.getByRole("button", { name: /Reload head/ }));
    await waitFor(() =>
      expect(screen.queryByText(/Head sync required/)).not.toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "AI Create" }));
    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
    const applyCalls = calls.filter(
      (c) =>
        c.url.includes("/api/proposals/") &&
        c.url.endsWith("/apply") &&
        c.method === "POST",
    );
    expect(applyCalls).toHaveLength(2);
  });
});
