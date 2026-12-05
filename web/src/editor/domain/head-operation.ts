import type { FrozenRequest } from "../../api";

/**
 * A head-changing operation whose outcome is unknown: the request
 * was sent, the response was lost, and the server may or may not
 * have committed it. The frozen request is the operation's
 * identity: a retry replays the exact URL, body and requestId.
 */
export type HeadOperation =
  | {
      kind: "save";
      workId: string;
      generation: number;
      baseRevisionId: string;
      frozen: FrozenRequest;
    }
  | {
      kind: "restore";
      workId: string;
      generation: number;
      baseRevisionId: string;
      targetRevisionId: string;
      frozen: FrozenRequest;
    }
  | {
      kind: "apply" | "reject";
      workId: string;
      generation: number;
      proposalId: string;
      frozen: FrozenRequest;
    };

/**
 * Coordinator-owned unresolved head-operation state. The token
 * protects an in-flight execution; recovery protects the logical
 * operation when no execution is in flight. One admission helper
 * checks both, synchronously, for every normal mutation, frozen
 * retry, reload and dirty continuation. `sync-required` (finding
 * 3's state) appears here only as the explicit-abandonment
 * target: a commit known to have happened, or possibly happened,
 * whose head has not been re-read yet.
 */
export type Recovery =
  | { kind: "none" }
  | { kind: "unknown"; operation: HeadOperation }
  | {
      kind: "sync-required";
      workId: string;
      generation: number;
      committedRevisionId?: string;
      reason: string;
    };

/** A parent-initiated retry of a panel-owned operation. */
export type RetrySignal = { operation: HeadOperation; nonce: number };

/** Two operations are the same retry target when they are the same frozen request. */
export function sameHeadOperation(a: HeadOperation, b: HeadOperation): boolean {
  return (
    a.kind === b.kind &&
    a.workId === b.workId &&
    a.generation === b.generation &&
    a.frozen.requestId === b.frozen.requestId &&
    a.frozen.method === b.frozen.method &&
    a.frozen.url === b.frozen.url &&
    a.frozen.body === b.frozen.body
  );
}

export function describeHeadOperation(op: HeadOperation): string {
  switch (op.kind) {
    case "save":
      return `save for work ${op.workId} (base ${op.baseRevisionId})`;
    case "restore":
      return `restore of ${op.targetRevisionId} in work ${op.workId}`;
    case "apply":
      return `apply for proposal ${op.proposalId}`;
    case "reject":
      return `reject for proposal ${op.proposalId}`;
  }
}
