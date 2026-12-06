# D9 visual refinement — Loreframe design system

Status: visual direction from #69, amended by proposed [#82 product map](product-map.md). #83 owns shared primitives and shell, #68 library and reusable picker/AI choice components, #63 workspace and production integration, #75 initialization, #64 guided editing and #65 integrated review. #62 is complete. This document specifies visual direction, selected component foundations and measurable acceptance, not proof of a rendered product. The maintainer reported that the current orderly layout still looks like a developer administration interface rather than a polished creative product.

## 1. Product direction

Loreframe is an AI-first interactive-story creation studio and a separate immersive reader/player, not a dashboard. Preserve the D9 workspace and D11 asset workflow, controller ownership, routes, authoritative content, and explicit approval. Borrow visual principles (clear navigation and typography, focused creative dialogue, canvas and inspector, image-first discovery), not other products' branding or code. Create a restrained, recognizable Loreframe identity.

[Historical #69 component specimen](../assets/studio-visual-system.svg) · [Current light-theme screen review set](product-map.md#2-screen-review-set)

The nine consolidated boards in the product map are the single proposed visual reference after maintainer-led refinement. Earlier specimens record design history, not alternative implementation targets. The SVG is an editable English design specimen; it uses schematic content and illustrative art, not actual provider output or a final screenshot. In production show real work data, controlled thumbnails and honest neutral placeholders, never invented artwork/metadata or fake AI progress.

## 2. Technology decision

Use **Radix Primitives + lucide-react + existing CSS custom properties**, with a small set of reusable Loreframe presentation components, styled in the modern restrained manner of shadcn/ui. Radix supplies unstyled accessible interaction primitives; Lucide supplies consistent line icons. The current React/Vite project has no Tailwind or UI component dependency, and already has shared semantic tokens in `web/src/renderer/tokens.css`. Adopting all of shadcn/ui would normally add Tailwind/Vite styling setup; avoid a global CSS/build migration in this slice. Do not introduce Radix Themes, Mantine, a competing component suite or another icon pack. Prefer ordinary native form elements for simple fields rather than replacing them indiscriminately. Use individual required Radix packages (e.g. Dialog, AlertDialog, DropdownMenu, Tooltip, Tabs; only those actually needed) and named Lucide imports. Verify React 19 compatibility and dependency/license/lockfile/build impact at #83 implementation; no exact versions assumed by this design.

References: [Radix introduction](https://www.radix-ui.com/primitives/docs/overview/introduction), [Radix styling](https://www.radix-ui.com/primitives/docs/guides/styling), [Lucide React](https://lucide.dev/guide/react/), [shadcn Vite setup](https://ui.shadcn.com/docs/installation/vite).

Create a small presentation-only shared component directory (e.g. `web/src/ui/`) for reusable visual primitives with clear typed props, not a new app state layer. Reuse existing native controls and semantic components when appropriate. Keep workbench/head/creator/player controllers and their current lifecycle outside visual primitives. Do not replace a synchronous departure/admission confirmation with an asynchronous modal that changes navigation ordering, bypasses an existing guard or drops a held request. Preserve existing guard semantics until an explicitly verified equivalent can be introduced. Radix portal content must inherit the active theme and accessible labels. No global CSS reset that changes scene geometry, artwork colors or input semantics.

## 3. Shared visual language

Retain one token authority; evolve `--lf-*` in renderer/tokens.css and map existing studio aliases to shared semantic tokens rather than creating a parallel color system. Example visual targets below; adjust exact shades for contrast and actual content, with paired light/dark values.

| Token role | Light target | Dark target |
| --- | --- | --- |
| Canvas | #F7F8FC | #15171E |
| Surface | #FFFFFF | #1D2029 |
| Muted surface | #F0F1F6 | #292D38 |
| Primary text | #202536 | #EEF0F7 |
| Muted text | #596275 | #A8B0C2 |
| Border | #DDE1EA | #373D4C |
| Accent | #5546C5 | #B7ABFF |
| On accent | #FFFFFF | #201A3F |
| Success text | #246B50 | #84C9A7 |

Keep warning/error/focus/disabled colors semantic and contrast-tested, never encode meaning only by color. One accent per action hierarchy, subdued surfaces, sparing borders and shadows (elevated menus/modals, not every row). Refine typography: system sans stack with readable Chinese fallback; approx. 14–16px body, 12–13px supporting metadata, 18–22px pane titles, 26–32px major page heading; clear line heights and weights. Use a consistent 4/8/12/16/24/32px spacing scale, 6–12px radius family and consistent 16/20px line icons. No network font dependency, emoji as primary control icons, arbitrary gradients, neon effects, dense all-caps sections or unnecessary nested cards. Primary actions should be visually clear; icon-only actions have accessible localized names and tooltips where helpful. Target comfortable 44px interactive controls on touch layouts, appropriate dense desktop controls with focus indicators. WCAG AA contrast for normal text and meaningful UI boundaries; reduced-motion preference honored. Motion is short and purposeful; no simulated progress.

### Reusable primitive inventory

| Primitive | Rules |
| --- | --- |
| Button / icon button / link | Primary, secondary, ghost, destructive; consistent hover/focus/disabled/busy; native button types and link semantics. |
| Field / label / help / error | Shared spacing, actual invalid paths, preserve native text/numeric semantics and unsaved raw values; no hidden input reset. |
| Dialog / alert dialog / menu / tooltip / tabs | Use appropriate Radix primitives when beneficial; keyboard, focus restoration, dismissal and localized labels; existing operation and guard authority unchanged. |
| Surface / card / separator / status | Clear hierarchy; neutral status by default, semantic success/error only; not decorative chrome. |
| Search / filters / asset tile | Image-first controlled thumbnails, meaningful title/style/category, selected state, honest loading/error/empty; filters reflect real facets. |
| Pending / empty / feedback | Real lifecycle state, inline actionable errors and explicit retry; restrained skeleton where layout known; never animate fake Agent steps. |

Reuse through ordinary props and existing state owners. Local visual state (menu open/tooltip/tab) is not a second draft/session state machine. Keep renderer layout and authored art independent of theme.

## 4. Product surfaces and scope

**#83 — foundation and shared shell.** Shared primitives/tokens, navigation, gallery, saved-work entry and Studio library. Prefer a single high-salience action at a time. Desktop starts with a 12-column content grid, 24px gutters and 32px side padding at a representative 1440px; at phone widths use one content column and 16px side padding. On narrower viewports, use labeled panels instead of shrinking text or adding page-level horizontal overflow. Use the map's compact mobile navigation; hide redundant chrome, not destinations. Treat breakpoints as content-driven layout, not runtime identities.

**#63 — existing-work workspace.** AI conversation stays primary; proposal diff and actual contextual preview are secondary. In manual mode focus on the selected form or canvas and inspector. Use a separate Versions view and Advanced group rather than deep admin stacks. Read-only preview/status labels distinguish Saved, Draft, Proposal and Historical source with text, not color alone.

**#68 — library and picker.** Share image-first cards, real facets and controlled thumbnails across global library and contextual dialog/drawer. Label System/Shared/Story scopes and write destination in text; generation/recovery status reflects the durable contract. Treat image previews as assets, not links to provider URLs.

**#75 and #64 — initialization and guided editing.** The draft UI shares field/help/error primitives. The picker is consumed, not recreated; field validation remains anchored to the relevant resource/selection. Keep same-work selection and pending/raw input through responsive reflow.

**#65 — integrated visual quality.** Studio chrome is for creation; Play is immersive with only necessary session controls. Preserve assets' intrinsic colors, aspect ratios and #81 hit behavior; do not replace authored images with gradients or an admin overlay.

## 5. Evidence and acceptance

At #83/#68/#63/#75/#64 final PR heads, include actual before/after desktop and mobile screenshots at representative 1440px and 390px viewport widths (or document equivalent widths), both themes and both locales, for affected surfaces. #65 collects integrated screenshots: gallery, saved-work entry, Studio AI conversation, real proposal preview, manual editor, asset grid/selection, upload/generation/recovery, chat and scene. Include meaningful empty/loading/error and pending/disabled states; use actual fixture or real work data and clearly distinguish configured model evidence from deterministic tests. No polished SVG or external product screenshot substitutes for running UI.

Maintainer review must consider visual coherence, type/spacing, obvious actions, actual artwork quality, readability, uncluttered canvas, and distinction between authoring and playing. Compare against this design specimen and current baseline; fix demonstrated problems before #45 acceptance. Avoid measuring beauty by test count; tests verify semantics, not taste. Verify no clipped composer, page editor or actions, no horizontal overflow at supported mobile widths except deliberately scrollable canvas/regions, appropriate keyboard focus/escape/tab behavior, screen-reader labels, text expansion in zh-CN/en-US, contrast, reduced-motion, and unchanged artwork geometry. Run existing relevant UI/browser regression tests, production build and full final integrated gates; preserve dirty/invalid/uncertain operation guards, exact frozen request identity, proposal approval and session lifetime under modal/tab/locale/theme interactions. No automatic session creation/closing or domain mutation due to visual state. This file sets presentation rules; D11 owns its separately reviewed wire/scope change. No Axiom or #62 change.
