// Endpoint-specific factories bind one request ID to one exact payload.
import type { CreatorMessageResponse, CreatorSelection } from "./contracts";
import { freezeJson, freezeRaw, newRequestId, type FrozenRequest } from "./request";

/** Build a create-work frozen request (stable requestId, exact body). */
export function freezeCreateWork(input: {
  title: string;
  characterName: string;
  characterPersona: string;
  avatarCatalogId?: string;
  opening: string;
}): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson("POST", "/api/works", requestId, {
    requestId,
    title: input.title,
    character: {
      name: input.characterName,
      persona: input.characterPersona,
      ...(input.avatarCatalogId
        ? { avatarCatalogId: input.avatarCatalogId }
        : {}),
    },
    opening: input.opening,
  });
}

/** Build a restore frozen request (stable requestId, exact body). */
export function freezeRestore(
  workId: string,
  baseRevisionId: string,
  sourceRevisionId: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/works/${encodeURIComponent(workId)}/restore`,
    requestId,
    { requestId, baseRevisionId, sourceRevisionId },
  );
}

/** Build a creator-session creation frozen request. */
export function freezeCreateCreatorSession(workId: string): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/works/${encodeURIComponent(workId)}/creator-sessions`,
    requestId,
    { requestId },
  );
}

/**
 * Build a creator message frozen request. Selection is omitted when
 * absent, never null (D7 section 7).
 */
export function freezeCreatorMessage(
  sessionId: string,
  baseRevisionId: string,
  input: string,
  selection?: CreatorSelection,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/creator-sessions/${encodeURIComponent(sessionId)}/messages`,
    requestId,
    {
      requestId,
      baseRevisionId,
      input,
      ...(selection ? { selection } : {}),
    },
  );
}

/** Freeze a separate explicit follow-up to the original creator brief. */
export function freezeCreatorAssetChoice(
  sessionId: string,
  baseRevisionId: string,
  input: string,
  answer: CreatorMessageResponse,
  catalogId: string,
): FrozenRequest {
  if (answer.outcome !== "answer" || answer.runStatus !== "completed" ||
      answer.runRef.sessionId !== sessionId || !answer.runRef.runId ||
      !answer.assetChoices?.some(choice => choice.catalogId === catalogId)) {
    throw new Error("Asset choice is not in this completed Creator answer.");
  }
  return freezeCreatorMessage(sessionId, baseRevisionId, input, {
    kind: "catalog_asset", id: catalogId, answerRunId: answer.runRef.runId,
  });
}

/** Build a play-session creation frozen request. */
export function freezeCreatePlaySession(
  workId: string,
  revisionId: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson("POST", "/api/play-sessions", requestId, {
    requestId,
    workId,
    revisionId,
  });
}

/**
 * Build a proposal apply/reject frozen request. The endpoint takes
 * an empty body (the stored candidate is authoritative), so the
 * frozen request is the exact method + proposal path with an empty
 * body. The requestId is a client-side handle only; the server
 * replays by proposal identity, so retrying the same frozen
 * request is safe after an uncertain response.
 */
export function freezeProposalAction(
  proposalId: string,
  action: "apply" | "reject",
): FrozenRequest {
  return freezeRaw(
    "POST",
    `/api/proposals/${encodeURIComponent(proposalId)}/${action}`,
    newRequestId(),
    "",
  );
}
