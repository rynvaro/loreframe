import { mapDraftProblems } from "./draft-validation";
import { planGuidedContent, type GuidedContent } from "./guided-content";
import { planScene } from "./guided-scene";
import type { LibraryAsset } from "../../api";
import {
  describeApiError, type ApiErrorDetail, type AssetSummary, type ElementKind, type FrozenRequest, type LoreFrameClient,
} from "../../api";
import type { Operation } from "../operations";
import type { AddKind, ResourceSelection } from "./editor-contracts";
import { draftText, editDraft, editDraftBatch, removeDraftElement, makeResource, projectDraft } from "./draft";
import { readHead, reloadHead, saveHead, refreshCommittedHead, type HeadCommands } from "./workbench-head";
import { emptyScope, type EditorSnapshot } from "./workbench-state";
import { describeHeadOperation, sameHeadOperation, type HeadOperation } from "./head-operation";

export const LIST_PAGE_SIZE = 20;
const BUSY = "A save, apply or restore is still in progress; wait for it to finish before starting another action.";
type EditorAPI = Pick<LoreFrameClient, "getWork" | "getRevision" | "listProposals" | "getProposal" | "saveRevision">;

export class WorkbenchCoordinator {
  private state = emptyScope();
  private listeners = new Set<() => void>();
  private token: object | null = null;
  private proposalSequence = 0;
  private pendingProposalSelection: number | null = null;
  private proposalListSequence = 0;
  private retryNonce = 0;

  constructor(private readonly client: EditorAPI) {}

  readonly getSnapshot = () => this.state;
  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  private change(patch: Partial<EditorSnapshot>) {
    const previous = this.state;
    const next = { ...previous, ...patch };
    if ((patch.proposals || patch.selectedProposal) && next.workGen === previous.workGen) {
      const index = new Map(next.proposalIndex);
      for (const summary of [...(patch.proposals ?? []), ...(patch.selectedProposal ? [patch.selectedProposal] : [])]) {
        const known = index.get(summary.proposalId);
        // Late pending reads cannot reopen an immutable terminal outcome.
        if (known?.status !== "pending" && summary.status === "pending" && known) continue;
        const { proposalId, workId, baseRevisionId, status, createdAt, resolvedAt, appliedRevisionId, headline, changeCount } = summary;
        index.set(proposalId, { proposalId, workId, baseRevisionId, status, createdAt, resolvedAt, appliedRevisionId, headline, changeCount });
      }
      next.proposalIndex = index;
    }
    if (next.buffer.length === 0 && previous.buffer.length !== 0) {
      next.bufferBase = null;
      next.baseDefinition = null;
      next.inspectedHead = null;
    }
    if (next.head !== previous.head || next.buffer !== previous.buffer || next.baseDefinition !== previous.baseDefinition) {
      const draft = projectDraft(next.head, next.buffer, next.baseDefinition);
      next.workingDefinition = draft.workingDefinition;
      if (draft.draftError) next.error = draft.draftError;
      const selectedPage = next.selection?.kind === "page" ? next.selection.id :
        next.selection?.kind === "element" ? next.selection.pageId : null;
      const definition = next.workingDefinition;
      if (!next.formInvalid && next.workGen === previous.workGen && selectedPage &&
          definition?.pages[definition.entryPageId] && !definition.pages[selectedPage] &&
          previous.workingDefinition?.pages[selectedPage]) {
        next.selection = { kind: "page", id: definition.entryPageId };
        next.notice = "The selected page is no longer in this draft. Preview shows the entry page.";
      }
    }
    if (next.buffer !== previous.buffer) next.operationsText = draftText(next.buffer);
    if (next.operationsText !== previous.operationsText || next.head !== previous.head) next.draftProblems = [];
    next.dirty = next.buffer.length > 0 || next.formInvalid;
    next.staleDraft = next.buffer.length > 0 && next.bufferBase !== null &&
      (next.bufferBase !== next.head?.revisionId || (next.inspectedHead !== null && next.inspectedHead !== next.bufferBase));
    next.busy = this.token !== null;
    next.editsBlocked = next.busy || next.recovery.kind !== "none";
    this.state = next;
    this.listeners.forEach((listener) => listener());
  }

  isCurrent = (generation: number, workId: string) =>
    this.state.workGen === generation && this.state.openWorkId === workId;

  private resetScope(workId: string | null) {
    this.proposalSequence += 1;
    this.proposalListSequence += 1;
    this.pendingProposalSelection = null;
    this.change({ ...emptyScope(), openWorkId: workId,
      workGen: this.state.workGen + 1, formEpoch: this.state.formEpoch + 1 });
  }

  private departureRefusal(action: string): string | null {
    if (this.token) return BUSY;
    const { recovery } = this.state;
    if (recovery.kind !== "unknown") return null;
    return `The ${describeHeadOperation(recovery.operation)} response was lost. Retry the same ${recovery.operation.kind} or abandon it before ${action}.`;
  }

  // A route permit can be checked without mutating the current presentation.
  readyToLeave = (): boolean => !this.departureRefusal("leaving this work") && !this.state.dirty;

  private canLeaveScope(): boolean {
    const refusal = this.departureRefusal("leaving this work");
    if (refusal) { this.setError(refusal); return false; }
    if (this.state.dirty) {
      this.setError("Save or discard your edits before leaving this work.");
      return false;
    }
    return true;
  }

  openWork = (workId: string): boolean => {
    if (!this.canLeaveScope()) return false;
    this.resetScope(workId);
    const generation = this.state.workGen;
    void this.loadHead(workId, generation);
    void this.loadProposals(workId, generation);
    return true;
  };

  leaveForNewWork = () => {
    if (!this.canLeaveScope()) return false;
    this.resetScope(null);
    return true;
  };

  loadMoreProposals = async () => {
    const { openWorkId, workGen, proposalsCursor } = this.state;
    if (openWorkId && proposalsCursor) await this.loadProposals(openWorkId, workGen, proposalsCursor);
  };

  // The UI owns confirmation rendering; the coordinator decides whether
  // an action may start and whether Save-and-continue is available.
  guard = (headWrite = false, allowSave = true) => {
    const { recovery, staleDraft, dirty, head } = this.state;
    const refusal = this.departureRefusal("starting another action") ??
      (recovery.kind === "sync-required" && headWrite
        ? "The head needs to be reloaded before this action: reload the head first." : null);
    if (refusal) { this.setError(refusal); return null; }
    return { dirty, base: head?.revisionId ?? "", allowSave: recovery.kind === "none" && !staleDraft && allowSave };
  };

  private admissionRefusal = (retryOf?: HeadOperation, reload = false): string | null => {
    if (this.token) return BUSY;
    const rec = this.state.recovery;
    if (rec.kind === "unknown") {
      if (retryOf && sameHeadOperation(rec.operation, retryOf)) return null;
      return `The ${describeHeadOperation(rec.operation)} response was lost. Retry the same ${rec.operation.kind} or abandon it before ${reload ? "reloading the head" : "starting another action"}.`;
    }
    if (rec.kind === "sync-required" && !reload) {
      return "The head needs to be reloaded before any new head write: reload the head first.";
    }
    return null;
  };

  private acquire(retryOf?: HeadOperation, reload = false): object | null {
    if (this.admissionRefusal(retryOf, reload)) return null;
    this.proposalSequence += 1;
    const token = {};
    this.token = token;
    this.change({});
    return token;
  }

  acquireMutation = (retryOf?: HeadOperation) => this.acquire(retryOf);
  releaseMutation = (token: object) => {
    if (this.token !== token) return;
    this.token = null;
    this.change({});
  };

  private proposalSelectionBlocked = () => this.token !== null || this.state.recovery.kind === "unknown";

  canDispatchCreator = (gen: number, id: string, baseRevisionId: string, target?: ResourceSelection | null): boolean => {
    const { head, editsBlocked } = this.state;
    if (!this.isCurrent(gen, id) || editsBlocked || !head || head.revisionId !== baseRevisionId) return false;
    if (!target) return true;
    const def = head.definition;
    switch (target.kind) {
      case "work": case "opening": case "entryPage": return true;
      case "character": return Boolean(def.characters[target.id]);
      case "page": return Boolean(def.pages[target.id]);
      case "element": return Boolean(def.pages[target.pageId]?.elements.some(e => e.id === target.id));
      case "action": return Boolean(def.actions[target.id]);
      case "variable": return Boolean(def.variables[target.id]);
      case "worldbook": return Boolean(def.worldbook[target.id]);
      case "asset": return Boolean(def.assets[target.id]);
    }
  };

  reportPreviewValidation = (gen: number, id: string, base: string, operations: string, details: readonly ApiErrorDetail[]) => {
    const { bufferBase, head, operationsText, workingDefinition, buffer, formInvalid, staleDraft, editsBlocked } = this.state;
    if (!this.isCurrent(gen, id) || !head || base !== (bufferBase ?? head.revisionId) || operations !== operationsText ||
        formInvalid || staleDraft || editsBlocked) return;
    const problems = mapDraftProblems(details, workingDefinition, buffer);
    if (problems.length) this.change({ draftProblems: problems });
  };

  setPreviewChoice = (value: EditorSnapshot["previewChoice"]) => this.change({ previewChoice: value });
  setSelectedProposal = (value: EditorSnapshot["selectedProposal"]) => this.change({ selectedProposal: value });
  setNotice = (value: string | null) => this.change({ notice: value });
  private setError = (value: string | null) => this.change({ error: value });

  private headCommands(): HeadCommands {
    return {
      api: this.client, snapshot: this.getSnapshot, change: (patch) => this.change(patch),
      isCurrent: this.isCurrent, owns: (token) => this.token === token,
      acquire: (retry, reload) => this.acquire(retry, reload), release: this.releaseMutation,
      refusal: this.admissionRefusal, reloadProposals: this.loadProposals,
      pageSize: LIST_PAGE_SIZE,
    };
  }

  private loadHead = async (workId: string, gen: number) => {
    try {
      const detail = await readHead(this.client, workId);
      if (this.isCurrent(gen, workId)) this.change({
        head: detail, headError: null, previewChoice: { kind: "revision", revisionId: detail.revisionId },
      });
    } catch (error) {
      if (this.isCurrent(gen, workId)) this.change({ headError: describeApiError(error) });
    }
  };

  loadProposals = async (workId: string, gen: number, cursor?: string) => {
    const seq = cursor ? this.proposalListSequence : ++this.proposalListSequence;
    const current = () => this.isCurrent(gen, workId) && seq === this.proposalListSequence &&
      (!cursor || cursor === this.state.proposalsCursor);
    try {
      const page = await this.client.listProposals(workId, LIST_PAGE_SIZE, cursor, "newest");
      if (!current()) return;
      const proposals = cursor
        ? [...new Map([...this.state.proposals, ...page.items].map(item => [item.proposalId, item])).values()]
        : page.items;
      this.change({
        proposals,
        proposalsCursor: page.nextCursor, proposalsHasMore: Boolean(page.nextCursor),
      });
    } catch (error) {
      if (current()) this.setError(describeApiError(error));
    }
  };

  save = (after?: (revisionId: string) => void, frozen?: FrozenRequest, onAccepted?: () => void) =>
    saveHead(this.headCommands(), after, frozen, onAccepted);

  reloadHead = () => reloadHead(this.headCommands());

  discard = (): boolean => {
    if (this.token) { this.setError(BUSY); return false; }
    const recovery = this.state.recovery;
    if (recovery.kind === "unknown") {
      this.setError(`The ${describeHeadOperation(recovery.operation)} response was lost. Retry the same ${recovery.operation.kind} or abandon it before discarding the buffer.`);
      return false;
    }
    this.change({
      buffer: [], bufferBase: null, baseDefinition: null, inspectedHead: null,
      formEpoch: this.state.formEpoch + 1, formInvalid: false, notice: "Unsaved edits discarded.",
    });
    return true;
  };

  onOperation = (op: Operation) => {
    if (this.state.editsBlocked) return;
    this.change({ ...editDraft(this.state, op), notice: null });
  };

  applyGuidedScene = (asset: LibraryAsset, pageId?: string) => {
    const { openWorkId, workingDefinition, editsBlocked, formInvalid, staleDraft } = this.state;
    if (!openWorkId || !workingDefinition || editsBlocked || formInvalid || staleDraft) return false;
    const plan = planScene(workingDefinition, asset, openWorkId, pageId);
    const next = plan && editDraftBatch(this.state, plan.operations);
    if (!plan || !next) return false;
    this.change({ ...next, selection: { kind: "page", id: plan.pageId },
      // The same-page replacement must refresh clean local form fields.
      formEpoch: this.state.formEpoch + 1, notice: null });
    return true;
  };

  applyGuidedContent = (input: GuidedContent) => {
    const { openWorkId, workingDefinition, editsBlocked, formInvalid, staleDraft } = this.state;
    if (!openWorkId || !workingDefinition || editsBlocked || formInvalid || staleDraft) return false;
    const plan = planGuidedContent(workingDefinition, openWorkId, input);
    const next = plan && editDraftBatch(this.state, plan.operations);
    if (!plan || !next) return false;
    this.change({ ...next, selection: plan.selection, formEpoch: this.state.formEpoch + 1, notice: null });
    return true;
  };

  onRemoveElement = (pageId: string, elementId: string) => {
    if (this.state.editsBlocked) return;
    const { selection, formInvalid } = this.state;
    if (formInvalid) {
      this.setError("Fix the invalid field value, or discard the form, before removing a resource.");
      return;
    }
    this.change({
      ...removeDraftElement(this.state, pageId, elementId),
      selection: selection?.kind === "element" && selection.id === elementId ? null : selection,
    });
  };

  addResource = (assets: readonly AssetSummary[], kind: AddKind, pageId?: string, elementKind?: ElementKind) => {
    const { workingDefinition, formInvalid, editsBlocked } = this.state;
    if (!workingDefinition || editsBlocked) return;
    if (formInvalid) {
      this.setError("Fix the invalid field value, or discard the form, before adding a resource.");
      return;
    }
    const resource = makeResource(workingDefinition, assets, kind, pageId, elementKind);
    if (resource) {
      this.change({ ...editDraft(this.state, resource.operation), selection: resource.selection, notice: null });
    }
  };

  onSelectResource = (next: ResourceSelection) => {
    if (this.state.editsBlocked) return;
    if (this.state.formInvalid) {
      this.setError("Fix the invalid field value, or discard the form, before switching resources.");
      return;
    }
    this.change({ error: null, selection: next });
  };

  onFormValidityChange = (valid: boolean) => {
    const error = this.state.error;
    this.change({
      formInvalid: !valid,
      error: valid && error?.startsWith("Fix the invalid field value") ? null : error,
    });
  };

  openProposal = async (proposalId: string, gen?: number, workId?: string, automatic = false) => {
    const g = gen ?? this.state.workGen;
    const wid = workId ?? this.state.openWorkId;
    if (!wid || !this.isCurrent(g, wid) || this.proposalSelectionBlocked()) return false;
    if (automatic && (this.state.selectedProposal || this.pendingProposalSelection !== null || this.state.editsBlocked)) return false;
    // Only the latest selection read may update the panel. Admission
    // and Back also invalidate this sequence, so an earlier read cannot
    // replace the operation's owner even after the operation completes.
    const seq = (this.proposalSequence += 1);
    this.pendingProposalSelection = seq;
    const canSelect = () =>
      this.isCurrent(g, wid) &&
      this.proposalSequence === seq &&
      !this.proposalSelectionBlocked();
    try {
      const detail = await this.client.getProposal(proposalId);
      if (!canSelect()) return false;
      if (detail.proposalId !== proposalId || detail.workId !== wid) {
        throw new Error("The proposal response did not match the selected proposal.");
      }
      this.change({ selectedProposal: detail, previewChoice: { kind: "proposal", proposalId } });
      return true;
    } catch (err) {
      if (canSelect()) this.setError(describeApiError(err));
      return false;
    } finally {
      if (this.pendingProposalSelection === seq) this.pendingProposalSelection = null;
    }
  };

  backToProposals = () => {
    if (this.proposalSelectionBlocked()) return;
    this.proposalSequence += 1;
    this.setSelectedProposal(null);

  };

  markProposalRejected = () => {
    const selected = this.state.selectedProposal;
    if (selected) this.setSelectedProposal({ ...selected, status: "rejected" });
  };

  handleApplied = (gen: number, workId: string, revisionId: string, token: object) => {
    const selected = this.state.selectedProposal;
    if (selected && this.isCurrent(gen, workId) && this.token === token) {
      this.setSelectedProposal({ ...selected, status: "applied", appliedRevisionId: revisionId });
    }
    return refreshCommittedHead(this.headCommands(), "apply", gen, workId, revisionId, token);
  };

  handleRestored = (gen: number, workId: string, revisionId: string, token: object) =>
    refreshCommittedHead(this.headCommands(), "restore", gen, workId, revisionId, token);

  handleActionLost = (operation: HeadOperation) => {
    if (!this.isCurrent(operation.generation, operation.workId)) return;
    this.change({ recovery: { kind: "unknown", operation } });
  };

  handleActionResolved = (operation: HeadOperation, syncReason?: string) => {
    if (!this.isCurrent(operation.generation, operation.workId)) return;
    const rec = this.state.recovery;
    if (rec.kind === "unknown" && !sameHeadOperation(rec.operation, operation)) return;
    if (syncReason) {
      this.change({ recovery: {
        kind: "sync-required", workId: operation.workId, generation: operation.generation, reason: syncReason,
      } });
    } else if (rec.kind === "unknown") {
      this.change({ recovery: { kind: "none" } });
    }
  };

  retryRecovery = (onSaveAccepted?: () => void) => {
    if (this.token !== null) return;
    const rec = this.state.recovery;
    if (rec.kind !== "unknown") return;
    if (rec.operation.kind === "save") {
      void this.save(undefined, rec.operation.frozen, onSaveAccepted);
      return;
    }
    this.change({ retrySignal: { operation: rec.operation, nonce: ++this.retryNonce } });
  };

  abandonRecovery = () => {
    if (this.token) return;
    const rec = this.state.recovery;
    if (rec.kind !== "unknown") return;
    this.change({
      recovery: {
        kind: "sync-required", workId: rec.operation.workId, generation: rec.operation.generation,
        reason: `Abandoned the ${describeHeadOperation(rec.operation)} request. The server may have committed it; reload the head to reconcile.`,
      },
      notice: "Abandoned the unresolved request. It may have committed on the server; reload the head to reconcile.",
    });
  };
}
