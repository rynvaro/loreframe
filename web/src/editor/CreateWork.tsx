import { studioStatus, useStudioText } from "./studio-copy";
// Create-work form (D5 section 3): a generic form collecting a
// title, initial character name/persona and authored opening text
// (and an optional approved avatar). The server constructs the valid
// chat-only definition with generated stable IDs; the client never
// invents one. Creation uses one frozen request: a lost response is
// retried with the same frozen body and requestId, never rebuilt.

import { useEffect, useRef, useState } from "react";
import type { Navigation } from "../application/navigation";
import { useLocale } from "../application/locale";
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
  navigation?: Navigation;
}

export function CreateWork({ client, assets, onCreated, onCancel, navigation }: CreateWorkProps) {
  const t = useStudioText();
  const { copy } = useLocale();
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

  // The canonical /studio/new route must not abandon a frozen
  // creation during a link or history traversal. Check synchronously,
  // including at the existing router's actual history commit boundary.
  const form = useRef({ version: 0, touched: false, blocked: false, submitting: false });
  const [departureBlocked, setDepartureBlocked] = useState(false);
  useEffect(() => navigation?.register({
    prepare() {
      return (proceed, isCurrent) => {
        const current = form.current;
        if (!isCurrent()) return;
        if (current.blocked) {
          setDepartureBlocked(true);
          return;
        }
        const version = current.version;
        if (current.touched && !window.confirm(copy.leaveCreate)) return;
        proceed(() => !current.blocked && current.version === version);
      };
    },
    warnOnUnload: () => form.current.touched || form.current.blocked,
  }), [navigation, copy.leaveCreate]);

  const submit = async (retryFrozen?: ReturnType<typeof freezeCreateWork>) => {
    const current = form.current;
    if (current.submitting || (current.blocked && !retryFrozen)) return;
    current.version++;
    current.blocked = true;
    current.submitting = true;
    setDepartureBlocked(false);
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
      current.blocked = false;
      current.touched = false;
      if (mountedRef.current) {
        onCreated(result.workId, result.revisionId);
      }
    } catch (err) {
      if (!mountedRef.current) return;
      if (err instanceof TransportError) {
        // The response was lost; the outcome is unknown. Keep the
        // frozen request and offer one explicit retry with the same
        // body and requestId. Never silently rebuild or resubmit.
        setLostFrozen(frozen);
        setError(
          "The create response was lost. The work may already exist; retry with the same request to replay it.",
        );
        return;
      }
      current.blocked = false;
      if (err instanceof ApiError) {
        setError(describeApiError(err));
      } else {
        setError(String(err));
      }
    } finally {
      current.version++;
      current.submitting = false;
      if (mountedRef.current) setPending(false);
    }
  };

  return (
    <div className="ed-panel">
      <h2>{t("Create a work")}</h2>
      <fieldset className="ed-freeze" disabled={pending || lostFrozen !== null} onChangeCapture={() => {
        form.current.touched = true;
        form.current.version++;
      }}>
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
      </fieldset>
      {departureBlocked && (pending || lostFrozen) ? <p role="alert">{copy.waitCreate}</p> : null}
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
                form.current.blocked = false;
                form.current.version++;
                setDepartureBlocked(false);
                setLostFrozen(null);
                setError(null);
              }}
            >
              {t("Discard lost request")}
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
