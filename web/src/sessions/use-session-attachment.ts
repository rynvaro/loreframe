import { useEffect } from "react";

// A real route unmount is deterministic. Page destruction only gives
// the existing owner a best-effort chance to run its ordinary cleanup.
export function useSessionAttachment(attach: () => () => void) {
  useEffect(() => {
    const detach = attach();
    let detached = false;
    const release = () => {
      if (detached) return;
      detached = true;
      detach();
    };
    const hide = (event: PageTransitionEvent) => {
      if (!event.persisted) release();
    };
    window.addEventListener("pagehide", hide);
    return () => {
      window.removeEventListener("pagehide", hide);
      release();
    };
  }, [attach]);
}
