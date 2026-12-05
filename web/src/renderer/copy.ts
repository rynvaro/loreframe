import { createContext, useContext } from "react";

// Presentation copy injected by the application. Renderer validation and
// geometry have no dependency on application locale or authored translations.
export type RendererText = (source: string) => string;
export const identityRendererText: RendererText = source => source;
export const RendererCopy = createContext<RendererText>(identityRendererText);
export const useRendererText = () => useContext(RendererCopy);
