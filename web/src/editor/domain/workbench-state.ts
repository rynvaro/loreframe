import type { DraftProblem } from "./draft-validation";
import type { ProposalDetail, ProposalSummary, RevisionDetail, WorkDefinition } from "../../api";
import type { Operation } from "../operations";
import type { PreviewChoice, ResourceSelection } from "./editor-contracts";
import type { Recovery, RetrySignal } from "./head-operation";

export interface EditorSnapshot {
  workGen: number;
  openWorkId: string | null;
  head: RevisionDetail | null;
  headError: string | null;
  buffer: Operation[];
  bufferBase: string | null;
  baseDefinition: WorkDefinition | null;
  workingDefinition: WorkDefinition | null;
  operationsText: string;
  selection: ResourceSelection | null;
  proposals: ProposalSummary[];
  proposalIndex: ReadonlyMap<string, ProposalSummary>;
  proposalsCursor: string | undefined;
  proposalsHasMore: boolean;
  selectedProposal: ProposalDetail | null;
  previewChoice: PreviewChoice | null;
  formInvalid: boolean;
  formEpoch: number;
  dirty: boolean;
  staleDraft: boolean;
  busy: boolean;
  editsBlocked: boolean;
  saving: boolean;
  recovery: Recovery;
  retrySignal: RetrySignal | null;
  staleHead: string | null;
  committedRevisionId: string | null;
  inspectedHead: string | null;
  notice: string | null;
  error: string | null;
  draftProblems: DraftProblem[];
}

export function emptyScope(): EditorSnapshot {
  return {
    workGen: 0, openWorkId: null, head: null, headError: null,
    buffer: [], bufferBase: null, baseDefinition: null, workingDefinition: null, operationsText: "[]",
    selection: null, proposals: [], proposalIndex: new Map(), proposalsCursor: undefined, proposalsHasMore: false,
    selectedProposal: null, previewChoice: null, formInvalid: false, formEpoch: 0,
    dirty: false, staleDraft: false, busy: false, editsBlocked: false, saving: false,
    recovery: { kind: "none" }, retrySignal: null, staleHead: null, committedRevisionId: null,
    inspectedHead: null, notice: null, error: null, draftProblems: [],
  };
}
