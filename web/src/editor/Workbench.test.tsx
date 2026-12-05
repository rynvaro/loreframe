// Integrated workbench tests (T12 acceptance). A small in-memory
// fake backend implements the real T09/T10 routes the workbench
// calls, so the flows run through the actual client, buffer and
// panels: create/edit/save, lost-response retry with byte-identical
// body, stale-base conflict with dirty-buffer retention, theme
// switching with a dirty buffer, assistant proposal review/apply,
// 422 no-valid-candidate, restore and play entry.

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { Workbench } from "./Workbench";
import { applyOperations } from "./operations";
import type { Operation, ProposalDetail, WorkDefinition } from "./api";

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

class FakeBackend {
  works = new Map<string, FakeWork>();
  workCounter = 0;
  revisionCounter = 0;
  proposalCounter = 0;
  sessionCounter = 0;
  playCounter = 0;
  /** Number of upcoming save attempts that fail at transport level. */
  saveTransportFailures = 0;
  /** When set, the next creator message with this input fails this way. */
  creatorFailure: "none" | "transport" | "not_found" = "none";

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
      return jsonResponse(200, {
        items: [...this.works.values()].map((work) => ({
          workId: work.id,
          headRevisionId: work.headRevisionId,
          title: work.revisions.find((r) => r.id === work.headRevisionId)?.title ?? "",
          createdAt: "2026-12-05T00:00:00Z",
          updatedAt: "2026-12-05T00:00:00Z",
        })),
      });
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
        return jsonResponse(200, {
          workId,
          headRevisionId: work.headRevisionId,
          title: head.title,
          createdAt: "2026-12-05T00:00:00Z",
          updatedAt: "2026-12-05T00:00:00Z",
        });
      }
      if (rest === "/revisions" && method === "GET") {
        return jsonResponse(200, {
          items: work.revisions.map((r) => ({
            workId,
            revisionId: r.id,
            parentRevisionId: r.parentId ?? undefined,
            source: r.source,
            title: r.title,
            createdAt: r.createdAt,
          })),
        });
      }
      const revisionMatch = rest.match(/^\/revisions\/([^/]+)$/);
      if (revisionMatch && method === "GET") {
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
        if (source.kind === "revision") {
          const revision = work.revisions.find((r) => r.id === source.revisionId);
          if (!revision) return errorResponse(404, "revision_not_found", "revision not found");
          return jsonResponse(200, {
            source: { kind: "revision", revisionId: revision.id },
            pageView: chatPageView(revision.id, revision.definition.pages.chat.title),
            chatInputDisabled: true,
          });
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
          return jsonResponse(200, {
            source: { kind: "manual", baseRevisionId: base.id },
            pageView: chatPageView(undefined, candidate.pages.chat.title),
            chatInputDisabled: true,
          });
        }
        if (source.kind === "proposal") {
          const proposal = work.proposals.find((p) => p.id === source.proposalId);
          if (!proposal) return errorResponse(404, "proposal_not_found", "proposal not found");
          return jsonResponse(200, {
            source: { kind: "proposal", baseRevisionId: proposal.baseRevisionId, proposalId: proposal.id, proposalStatus: proposal.status },
            pageView: chatPageView(undefined, proposal.candidate.pages.chat.title),
            chatInputDisabled: true,
          });
        }
        return errorResponse(400, "invalid_input", "unknown preview source");
      }
      if (rest === "/proposals" && method === "GET") {
        return jsonResponse(200, {
          items: work.proposals.map((p) => ({
            proposalId: p.id,
            workId,
            baseRevisionId: p.baseRevisionId,
            status: p.status,
            appliedRevisionId: p.appliedRevisionId,
            createdAt: "2026-12-05T00:00:00Z",
          })),
        });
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
      return jsonResponse(201, {
        sessionId: `play_${this.playCounter}`,
        dialogueSessionId: `dlg_${this.playCounter}`,
        workId: body.workId,
        revisionId: body.revisionId,
        state: {},
        view: chatPageView(body.revisionId, revision.definition.pages.chat.title),
      });
    }
    const playDelete = path.match(/^\/api\/play-sessions\/([^/]+)$/);
    if (playDelete && method === "DELETE") {
      return new Response(null, { status: 204 });
    }
    return errorResponse(404, "not_found", `no fake route for ${method} ${path}`);
  }
}

function setupBackend() {
  const backend = new FakeBackend();
  const calls: { url: string; method: string; body: string | undefined }[] = [];
  const fetchFn = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({
      url,
      method: init?.method ?? "GET",
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    return backend.handle(url, init);
  });
  vi.stubGlobal("fetch", fetchFn);
  return { backend, calls, fetchFn };
}

async function createWorkThroughUi(user: ReturnType<typeof userEvent.setup>) {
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
      expect(screen.getByText(/response was lost/)).toBeInTheDocument(),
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
      expect(screen.getByText(/Reloaded head rev_external/)).toBeInTheDocument(),
    );
    // The buffer is still there after the explicit reload.
    expect((screen.getByLabelText("Title") as HTMLInputElement).value).toBe(
      "Stale Edit",
    );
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
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(screen.getByText("Proposal review")).toBeInTheDocument(),
    );
    expect(screen.getAllByText(/persona/).length).toBeGreaterThan(0);

    await user.click(screen.getByRole("button", { name: "Apply proposal" }));
    await waitFor(() =>
      expect(screen.getByText(/Proposal applied as revision/)).toBeInTheDocument(),
    );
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

  it("starts a play session from a saved revision", async () => {
    const user = userEvent.setup();
    setupBackend();
    render(<Workbench />);
    await createWorkThroughUi(user);

    await user.click(screen.getByRole("button", { name: "Inspect" }));
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Play this revision" }),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Play this revision" }));
    await waitFor(() =>
      expect(screen.getByText(/Play session play_/)).toBeInTheDocument(),
    );
    expect(screen.getByText(/Interactive play/)).toBeInTheDocument();
  });
});
