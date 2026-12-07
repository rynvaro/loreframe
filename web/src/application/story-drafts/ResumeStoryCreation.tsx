import { useEffect, useState } from "react";
import { FileText } from "lucide-react";
import type { LoreFrameClient, StoryDraftSummary } from "../../api";
import { RouteLink } from "../chrome";
import { studioDraftPath, type Navigation } from "../navigation";
import { useLocale } from "../locale";
import { useDraftCopy } from "./copy";
import "./story-drafts.css";

export function ResumeStoryCreation({ client, navigation }: { client: LoreFrameClient; navigation: Navigation }) {
  const t = useDraftCopy();
  const { locale } = useLocale();
  const [items, setItems] = useState<StoryDraftSummary[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    let mounted = true;
    void client.listStoryDrafts().then(result => { if (mounted) setItems(result.items.filter(item => item.version > 1)); },
      () => { if (mounted) setFailed(true); });
    return () => { mounted = false; };
  }, [client, retry]);
  if (!failed && !items?.length) return null;
  return <details className="lf-draft-shelf">
    <summary>{t.continueSetup}</summary>
    {failed ? <div role="alert"><p>{t.failed}</p><button type="button" className="lf-product-button"
      onClick={() => { setFailed(false); setRetry(n => n + 1); }}>{t.retry}</button></div>
      : <ul>{items?.map(item => <li key={item.draftId}>
        <FileText aria-hidden="true" size={22} />
        <div><h3>{item.title || t.untitled}</h3><time dateTime={item.updatedAt}>
          {Number.isFinite(Date.parse(item.updatedAt)) ? new Date(item.updatedAt).toLocaleString(locale) : ""}
        </time></div>
        <RouteLink path={studioDraftPath(item.draftId)} navigation={navigation}
          label={`${t.resume}: ${item.title || t.untitled}`} className="lf-product-button">{t.resume}</RouteLink>
      </li>)}</ul>}
  </details>;
}
