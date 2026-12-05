import { studioStatus, useStudioText } from "./studio-copy";
// Create-work form (D5 section 3): a generic form collecting a
// title, initial character name/persona and authored opening text
// (and an optional approved avatar). The server constructs the valid
// chat-only definition with generated stable IDs; the client never
// invents one. Creation uses one frozen request: a lost response is
// retried with the same frozen body and requestId, never rebuilt.

import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeCreateWork,
  LoreFrameClient,
  TransportError,
  type AssetSummary,
} from "../api";

export interface CreateWorkProps {
  client: LoreFrameClient;
  assets: AssetSummary[];
  onCreated: (workId: string, revisionId: string) => void;
  onCancel: () => void;
}

export function CreateWork({ client, assets, onCreated, onCancel }: CreateWorkProps) {
  const t = useStudioText();
  const [title, setTitle] = useState("");
  const [characterName, setCharacterName] = useState("");
  const [persona, setPersona] = useState("");
  const [opening, setOpening] = useState("");
  const [avatarCatalogId, setAvatarCatalogId] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lostFrozen, setLostFrozen] =
    useState<ReturnType<typeof freezeCreateWork> | null>(null);
  // Whether this form is still mounted: a create that resolves
  // after the author navigated away (Cancel, or a work selected
  // from the toolbar) must not reopen the created work.
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const submit = async (retryFrozen?: ReturnType<typeof freezeCreateWork>) => {
    setError(null);
    setLostFrozen(null);
    setPending(true);
    const frozen =
      retryFrozen ??
      freezeCreateWork({
        title,
        characterName,
        characterPersona: persona,
        avatarCatalogId: avatarCatalogId || undefined,
        opening,
      });
    try {
      const result = await client.createWork(frozen);
      if (mountedRef.current) {
        onCreated(result.workId, result.revisionId);
      }
    } catch (err) {
      if (err instanceof TransportError) {
        // The response was lost; the outcome is unknown. Keep the
        // frozen request and offer one explicit retry with the same
        // body and requestId. Never silently rebuild or resubmit.
        setLostFrozen(frozen);
        setError(
          "The create response was lost. The work may already exist; retry with the same request to replay it.",
        );
        setPending(false);
        return;
      }
      if (err instanceof ApiError) {
        setError(describeApiError(err));
      } else {
        setError(String(err));
      }
    } finally {
      setPending(false);
    }
  };

  return (
    <div className="ed-panel">
      <h2>{t("Create a work")}</h2>
      <div className="ed-field">
        <label>
          {t("Title")}<input
            type="text"
            value={title}
            onChange={(event) => setTitle(event.target.value)}
          />
        </label>
      </div>
      <div className="ed-field">
        <label>
          {t("Character name")}<input
            type="text"
            value={characterName}
            onChange={(event) => setCharacterName(event.target.value)}
          />
        </label>
      </div>
      <div className="ed-field">
        <label>
          {t("Character persona")}<textarea
            rows={3}
            value={persona}
            onChange={(event) => setPersona(event.target.value)}
          />
        </label>
      </div>
      <div className="ed-field">
        <label>
          {t("Opening text")}<textarea
            rows={3}
            value={opening}
            onChange={(event) => setOpening(event.target.value)}
          />
        </label>
      </div>
      <div className="ed-field">
        <label>
          {t("Avatar (optional)")}<select
            value={avatarCatalogId}
            onChange={(event) => setAvatarCatalogId(event.target.value)}
          >
            <option value="">{t("No avatar")}</option>
            {assets.map((a) => (
              <option key={a.catalogId} value={a.catalogId}>
                {a.catalogId} ({a.width}x{a.height})
              </option>
            ))}
          </select>
        </label>
      </div>
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {studioStatus(t, error)}
        </p>
      ) : null}
      <div className="ed-actions">
        <button
          type="button"
          className="ed-button ed-button-primary"
          disabled={pending || lostFrozen !== null || !title || !characterName || !persona || !opening}
          onClick={() => void submit()}
        >
          {pending ? t("Creating…") : t("Create work")}
        </button>
        {lostFrozen ? (
          <>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => void submit(lostFrozen)}
            >
              {t("Retry with the same request")}</button>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => {
                setLostFrozen(null);
                setError(null);
              }}
            >
              Discard lost request
            </button>
          </>
        ) : null}
        <button
          type="button"
          className="ed-button"
          // Cancel is blocked while a create is in flight or a
          // lost create is unresolved: leaving then would abandon
          // the request with no retry handle. An unresolved lost
          // request is abandoned explicitly via "Discard lost
          // request" instead.
          disabled={pending || lostFrozen !== null}
          onClick={onCancel}
        >
          {t("Cancel")}</button>
      </div>
    </div>
  );
}
