import { mapDraftProblems } from "./draft-validation";
import { ApiError, TransportError, describeApiError, type FrozenRequest, type LoreFrameClient } from "../../api";
import { buildSaveFrozen, frozenOperationsText } from "./draft";
import { describeHeadOperation, type HeadOperation } from "./head-operation";
import type { EditorSnapshot } from "./workbench-state";

type HeadAPI = Pick<LoreFrameClient, "getWork" | "getRevision" | "saveRevision" | "getProposal" | "listProposals">;

export interface HeadCommands {
  api: HeadAPI;
  snapshot(): EditorSnapshot;
  change(patch: Partial<EditorSnapshot>): void;
  isCurrent(generation: number, workId: string): boolean;
  owns(token: object): boolean;
  acquire(retry?: HeadOperation, reload?: boolean): object | null;
  release(token: object): void;
  refusal(retry?: HeadOperation, reload?: boolean): string | null;
  reloadProposals(workId: string, generation: number): Promise<void>;
  pageSize: number;
}

const BUSY = "A save, apply or restore is still in progress; wait for it to finish before starting another action.";

export async function readHead(api: Pick<HeadAPI, "getWork" | "getRevision">, workId: string) {
  const work = await api.getWork(workId);
  return api.getRevision(workId, work.headRevisionId);
}

function revisionPreview(revisionId: string) {
  return { kind: "revision" as const, revisionId };
}

export async function saveHead(
  port: HeadCommands, after?: (revisionId: string) => void, frozen?: FrozenRequest, onAccepted?: () => void,
) {
  const { head, openWorkId: workId, workGen: generation, formInvalid, staleDraft,
    bufferBase, operationsText, recovery, buffer, workingDefinition } = port.snapshot();
  if (!head || !workId) return;
  if (!frozen && (formInvalid || staleDraft)) {
    port.change({ error: "Correct invalid input or discard the stale draft before saving." });
    return;
  }
  if (!frozen && recovery.kind === "unknown") {
    const op = recovery.operation;
    port.change({ error: `The ${describeHeadOperation(op)} response was lost. Retry the same ${op.kind} or abandon it before saving again.` });
    return;
  }
  const baseRevisionId = bufferBase ?? head.revisionId;
  const effective = frozen ?? buildSaveFrozen(workId, baseRevisionId, operationsText);
  const operation: HeadOperation = { kind: "save", workId, generation, baseRevisionId, frozen: effective };
  const retry = frozen ? operation : undefined;
  const token = port.acquire(retry);
  if (!token) {
    port.change({ error: port.refusal(retry) ?? BUSY });
    return;
  }
  const current = () => port.isCurrent(generation, workId) && port.owns(token);
  const consumedDraft = () => frozenOperationsText(effective) === port.snapshot().operationsText
    ? { buffer: [], bufferBase: null, baseDefinition: null } : {};
  port.change({ saving: true, error: null, draftProblems: [], staleHead: null, committedRevisionId: null,
    ...(frozen ? { recovery: { kind: "none" } } : {}) });
  let continuation: string | null = null;
  try {
    const result = await port.api.saveRevision(workId, effective);
    if (!current()) return;
    try {
      const detail = await readHead(port.api, workId);
      if (!current()) return;
      const advanced = detail.revisionId !== result.revisionId;
      if (after && !advanced) continuation = result.revisionId;
      port.change({
        ...consumedDraft(), head: detail, previewChoice: revisionPreview(detail.revisionId),
        notice: advanced
          ? `Saved as revision ${result.revisionId}; the head has since advanced to ${detail.revisionId}.`
          : `Saved as revision ${result.revisionId}.`,
        ...(after && advanced ? {
          error: `Saved as revision ${result.revisionId}, but the head has since advanced to ${detail.revisionId}; the requested follow-up did not run. Reload the head and try it again.`,
        } : {}),
      });
    } catch (readError) {
      if (!current()) return;
      port.change({
        ...consumedDraft(), committedRevisionId: result.revisionId, previewChoice: revisionPreview(result.revisionId),
        recovery: { kind: "sync-required", workId, generation, committedRevisionId: result.revisionId,
          reason: "The save committed, but the current head could not be read." },
        error: `Saved as revision ${result.revisionId}, but the head could not be reloaded: ${describeApiError(readError)}. The revision is committed; reload the head to see it.${after ? " The requested follow-up did not run." : ""}`,
      });
    }
    onAccepted?.();
  } catch (error) {
    if (!current()) return;
    if (error instanceof TransportError) {
      port.change({ recovery: { kind: "unknown", operation },
        error: "The save response was lost. Retry with the same request to replay the committed revision." });
    } else if (error instanceof ApiError && error.code === "stale_revision") {
      const staleHead = String(error.context.currentHeadRevisionId ?? "");
      port.change({
        staleHead, recovery: { kind: "sync-required", workId, generation,
          reason: "The save base is stale; reload the authoritative head." },
        error: `Stale base: ${describeApiError(error)} The head moved${staleHead ? ` to ${staleHead}` : ""}. Reload the head and reconcile explicitly; the buffer is kept and never auto-rebased.`,
      });
    } else {
      port.change({ error: describeApiError(error),
        ...(error instanceof ApiError && error.details.length && frozenOperationsText(effective) === operationsText
          ? { draftProblems: mapDraftProblems(error.details, workingDefinition, buffer) } : {}),
        ...(frozen ? {
        recovery: { kind: "sync-required", workId, generation,
          reason: "The retained save could not be replayed; reconcile the head before continuing." },
      } : {}) });
    }
  } finally {
    if (current()) port.change({ saving: false });
    port.release(token);
  }
  if (after && continuation !== null && port.isCurrent(generation, workId)) after(continuation);
}

export async function reloadHead(port: HeadCommands) {
  const { openWorkId: workId, workGen: generation, formInvalid, bufferBase, head } = port.snapshot();
  if (!workId) return;
  // Until the first read settles, it is the only authority for this scope.
  if (!head) {
    port.change({ error: "Open the work successfully before reloading its head." });
    return;
  }
  if (formInvalid) {
    port.change({ error: "Correct or explicitly discard invalid input before reloading the head." });
    return;
  }
  const token = port.acquire(undefined, true);
  if (!token) { port.change({ error: port.refusal(undefined, true) ?? BUSY }); return; }
  const current = () => port.isCurrent(generation, workId) && port.owns(token);
  try {
    const detail = await readHead(port.api, workId);
    if (!current()) return;
    const proposal = port.snapshot().selectedProposal;
    const refreshed = proposal ? await port.api.getProposal(proposal.proposalId) : null;
    const page = await port.api.listProposals(workId, port.pageSize, undefined, "newest");
    if (!current()) return;
    const scoped = port.snapshot();
    const stale = scoped.buffer.length > 0 && bufferBase !== detail.revisionId;
    port.change({
      head: detail, staleHead: null, committedRevisionId: null, error: null,
      inspectedHead: stale ? detail.revisionId : null,
      ...(stale ? {} : { previewChoice: revisionPreview(detail.revisionId) }),
      notice: stale
        ? `The current head is ${detail.revisionId}; your edits are still based on ${bufferBase ?? head.revisionId}. Discard the buffer to work from the new head.`
        : `Reloaded head ${detail.revisionId}.`,
      ...(refreshed && scoped.selectedProposal?.proposalId === proposal?.proposalId
        ? { selectedProposal: refreshed } : {}),
      proposals: page.items, proposalsCursor: page.nextCursor, proposalsHasMore: Boolean(page.nextCursor),
      ...(scoped.recovery.kind === "sync-required" ? { recovery: { kind: "none" } } : {}),
    });
  } catch (error) {
    if (current()) port.change({ error: describeApiError(error) });
  } finally {
    port.release(token);
  }
}

export async function refreshCommittedHead(
  port: HeadCommands, kind: "apply" | "restore", generation: number,
  workId: string, revisionId: string, token: object,
) {
  // The panel hands off its already-acquired token. Hold it through
  // authoritative reads; neither a late callback nor a reload acquires
  // a second token or installs a superseded plain POST receipt.
  const current = () => port.isCurrent(generation, workId) && port.owns(token);
  const label = kind === "apply" ? "Proposal applied as revision" : "Restored as new head revision";
  try {
    if (!current()) return;
    try {
      const detail = await readHead(port.api, workId);
      if (!current()) return;
      port.change({
        head: detail, previewChoice: revisionPreview(detail.revisionId),
        notice: detail.revisionId === revisionId
          ? `${label} ${revisionId}.` : `${label} ${revisionId}; the head is now ${detail.revisionId}.`,
      });
    } catch (error) {
      if (!current()) return;
      port.change({
        committedRevisionId: revisionId,
        recovery: { kind: "sync-required", workId, generation, committedRevisionId: revisionId,
          reason: `The ${kind === "apply" ? "proposal" : "restore"} committed, but the current head could not be read.` },
        error: `${label} ${revisionId}, but the head could not be reloaded: ${describeApiError(error)}. The revision is committed; reload the head to see it.`,
      });
    }
    if (kind === "apply" && current()) {
      port.change({ selectedProposal: null });
      await port.reloadProposals(workId, generation);
    }
  } finally {
    port.release(token);
  }
}
