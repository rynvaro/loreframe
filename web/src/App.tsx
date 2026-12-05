// Product entry (T12). The workbench is the product: creation,
// editing, preview, assistant review, history and play entry over
// the real API. The fixture-only renderer harness stays available
// for renderer regression coverage behind ?harness=1; it is not the
// product entry and never touches the API.

import { Workbench } from "./editor/Workbench";
import RendererHarness from "./renderer/RendererHarness";

export default function App() {
  const harness = new URLSearchParams(window.location.search).has("harness");
  if (harness) {
    return <RendererHarness />;
  }
  return <Workbench />;
}
