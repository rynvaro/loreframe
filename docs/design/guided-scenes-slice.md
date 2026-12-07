# Guided backgrounds and contextual preview

This slice of #64 covers creating a scene or replacing its background from the
approved asset library and seeing the current draft without first saving.
It does not change AI search, proposal creation, historical revisions, or any
Go API. The rest of #64 includes guided chat/image/text/interaction editing
and field-level validation and still needs separate acceptance.

- From Pages & scenes, Add scene opens the existing story-scoped picker.
  Replace background is in the scene canvas. Both reuse Studio's asset browse,
  upload and SVG registration controls instead of adding a second library.
  All approved images can be chosen; their catalog roles help filter searches,
  rather than imposing a background-only constraint.
- The chosen image and the page layout are staged in one existing coordinator
  publication against the same saved base. A matching work-local reference is
  reused; replacing a background does not mutate a reference shared with
  another page or element. The ratio is authoritative catalog metadata, not a
  guessed default. Cancel without selecting leaves the edit buffer unchanged.
- Canvas previews the selected page and current valid draft, then returns to
  the saved revision when clean. The separate Preview view starts from the
  selected page and follows that default until the user chooses a source
  explicitly. Proposal and saved version views keep their own exact sources.
  Manual canvas reads are briefly debounced, and a rendered preview is tied
  to the exact source, page and operation bytes so a late response is never
  displayed or interactive under a new selection.
- Save remains explicit. A removed temporary selection falls back to the
  entry page with a notice. A stale or invalid local draft does not request
  an apparently valid preview that omits the problematic edit.

## Rehearsal

Open a saved story in Studio, choose Add scene, and select `bookshop_v1`.
Check its image in the unsaved canvas, save, and note the 1.5 ratio in the
revision. Replace the background with `parcel_v1` (an Object in the catalog).
Check that the canvas changes before Save, the next revision has ratio 1.2,
and the previous saved revision still uses 1.5. Repeat on a phone and check
that cancel leaves the draft unchanged.

Advanced reference editing and guided selection have mutually exclusive asset
registration owners. The mounted Studio owner uses the workbench's departure
guard; registration does not replace that guard. The owner is kept while its
submission or exact outcome is unresolved. A guided picker that is idle can
close on discard or when its saved revision, target or form scope changes.
When discard removes the selected page, the coordinator selects the entry
page for the rail, inspector and canvas together; a pinned preview source
still resolves a missing page only within its own saved definition.
