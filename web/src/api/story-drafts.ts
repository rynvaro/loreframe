import { freezeJson, freezeRaw, newRequestId } from "./request";

export interface InitialWorldbookEntry { keywords?: string[]; content: string }
export interface StoryDraftContent {
  brief: string; title: string; characterName: string; characterPersona: string; opening: string;
  avatarCatalogId?: string;
  initialWorldbook?: InitialWorldbookEntry[];
}
export interface StoryDraftSummary { draftId: string; version: number; title: string; updatedAt: string }
export interface StoryDraft {
  draftId: string; version: number; state: "active" | "discarded" | "converted";
  content: StoryDraftContent; createdAt: string; updatedAt: string;
  workId?: string; revisionId?: string; latestGenerationRequestId?: string;
}
export interface StoryDraftIntent { brief: string; expectedVersion: number; includeInitialWorldbook: boolean }
export interface StoryDraftGeneration {
  draftId: string; requestId: string; expectedVersion: number; includeInitialWorldbook: boolean;
  status: "pending" | "succeeded" | "stale" | "failed" | "cancelled";
  publishedVersion?: number; suggestion?: StoryDraftContent; errorCode?: string;
  interrupted?: boolean; resumeIntent?: StoryDraftIntent;
}
export const storyDraftsPath = "/api/story-drafts";
export const storyDraftPath = (draftId: string) => `${storyDraftsPath}/${encodeURIComponent(draftId)}`;
export const draftGenerationPath = (draftId: string, requestId: string) =>
  `${storyDraftPath(draftId)}/generations/${encodeURIComponent(requestId)}`;

export function createStoryDraftRequest() {
  const requestId = newRequestId();
  return freezeJson("POST", storyDraftsPath, requestId, { requestId });
}
export function saveStoryDraftRequest(draftId: string, expectedVersion: number, content: StoryDraftContent) {
  const requestId = newRequestId();
  return freezeJson("PUT", storyDraftPath(draftId), requestId, { requestId, expectedVersion, content });
}
export function endStoryDraftRequest(draftId: string, expectedVersion: number, action: "discard" | "confirm") {
  const requestId = newRequestId();
  return freezeJson("POST", `${storyDraftPath(draftId)}/${action}`, requestId, { requestId, expectedVersion });
}
export function generateStoryDraftRequest(draftId: string, intent: StoryDraftIntent, resumeId?: string) {
  const requestId = resumeId ?? newRequestId();
  return freezeJson("POST", `${storyDraftPath(draftId)}/generations`, requestId,
    { requestId, ...intent, ...(resumeId ? { resumeInterrupted: true } : {}) });
}
export function cancelStoryDraftGenerationRequest(draftId: string, requestId: string) {
  return freezeRaw("POST", `${draftGenerationPath(draftId, requestId)}/cancel`, requestId, "");
}
