import type { LoreFrameClient } from "../api";
import { CreateWork } from "../editor/CreateWork";
import { CatalogStatus, useBundledCatalog } from "./catalog";
import { useLocale } from "./locale";
import { studioWorkPath, type Navigation } from "./navigation";

export function NewStory({ client, navigation }: { client: LoreFrameClient; navigation: Navigation }) {
  const { copy } = useLocale();
  const { state, retry } = useBundledCatalog(client);
  return <div className="lf-create-story">
    <section>
      <h1>{copy.startStory}</h1>
      <p>{copy.manualCreateIntro}</p>
    </section>
    <div>
      <CreateWork client={client} assets={state.kind === "ready" ? state.items : []} navigation={navigation}
        onCreated={workId => navigation.navigate(studioWorkPath(workId))}
        onCancel={() => navigation.navigate("/studio")} />
      <CatalogStatus state={state} retry={retry} />
    </div>
  </div>;
}
