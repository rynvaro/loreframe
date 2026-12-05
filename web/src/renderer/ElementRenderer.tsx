// Element dispatch (D3 section 3). The top-level renderer selects
// an implementation from the static component registry rather than
// adding story-specific branches. Unsupported kinds surface a
// controlled error; never silently substitute another kind.

import { componentRegistry } from "./registry";
import type { ElementRendererProps } from "./components/ElementComponents";

export function ElementRenderer(props: ElementRendererProps) {
  const Component = componentRegistry[props.element.kind];
  if (!Component) {
    return (
      <div className="lf-error" role="alert">
        Unsupported element kind {JSON.stringify(props.element.kind)}
      </div>
    );
  }
  return <Component {...props} />;
}
