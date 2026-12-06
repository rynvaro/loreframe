package work

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// Validation error codes. They mirror the D7 error envelope: a code,
// a human-readable message and field details with JSON paths.
const (
	// CodeRequestTooLarge covers an input document or operation batch
	// over its byte limit, before any decoding (D7 413).
	CodeRequestTooLarge = "request_too_large"
	// CodeMalformedRequest covers input that is not well-formed JSON
	// of the expected top-level shape, including trailing data (D7 400).
	CodeMalformedRequest = "malformed_request"
	// CodeCandidateTooLarge covers a decoded or operation-produced
	// candidate whose canonical serialized form exceeds MaxWorkBytes.
	// The request itself was acceptable; the resulting content is not
	// (D7 422), so it is distinct from CodeRequestTooLarge.
	CodeCandidateTooLarge = "candidate_too_large"
	// CodeDiffTooLarge covers a diff whose canonical serialized form
	// exceeds MaxDiffBytes (D7 422). The diff is rejected, never trimmed.
	CodeDiffTooLarge = "diff_too_large"
	// CodeInvalidInput covers well-formed input with invalid values:
	// unknown kinds or operations, missing or disallowed fields, empty
	// required values, invalid IDs and exceeded count limits.
	CodeInvalidInput = "invalid_input"
	// CodeInvalidWork covers definition-level problems.
	CodeInvalidWork = "invalid_work"
	// CodeInvalidReference covers dangling references.
	CodeInvalidReference = "invalid_reference"
	// CodeInvalidElement covers layout/element contract violations:
	// fields that do not belong to a kind and unsupported
	// layout/placement combinations.
	CodeInvalidElement = "invalid_element"
	// CodeInvalidGeometry covers invalid rects and aspect ratios.
	CodeInvalidGeometry = "invalid_geometry"
	// CodeInvalidType covers typed value mismatches against declared
	// variable types.
	CodeInvalidType = "invalid_type"
	// CodeDuplicateKey covers duplicate JSON keys and duplicate
	// element IDs within a page.
	CodeDuplicateKey = "duplicate_key"
	// CodeUnsupportedSchema covers schemaVersion values other than
	// CurrentSchemaVersion.
	CodeUnsupportedSchema = "unsupported_schema"
	// CodeInvalidAsset covers catalog references that are missing,
	// corrupt or of the wrong kind.
	CodeInvalidAsset = "invalid_asset"
)

// FieldError is one validation problem at a JSON path.
type FieldError struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`

	missingRequiredOperationField bool
}

// MissingRequiredOperationField distinguishes a missing operation field
// from other invalid_input values without reusing raw decoder text.
func (e FieldError) MissingRequiredOperationField() bool {
	return e.missingRequiredOperationField
}

// Validation error phases. The phase, not a detail code alone, selects
// the D7 error envelope; T09 owns the actual HTTP mapping.
const (
	// PhaseRequest: the raw document or operation batch exceeds its
	// byte limit (413 request_too_large) or is not well-formed JSON of
	// the expected shape, including duplicate keys and trailing data
	// (400 malformed_request).
	PhaseRequest = "request"
	// PhaseOperation: well-formed operation input is invalid, such as
	// an unknown operation, missing or disallowed fields, invalid
	// target IDs or too many operations (400 invalid_input).
	PhaseOperation = "operation"
	// PhaseCandidate: an accepted document or batch cannot produce a
	// valid candidate from its base: missing targets, invalid final
	// content, candidate_too_large or diff_too_large (422). Detail
	// codes such as invalid_input still refine the cause.
	PhaseCandidate = "candidate"
)

// ValidationError collects all problems found in one phase.
// Validation is not fail-fast: callers get every problem at once.
type ValidationError struct {
	Phase   string       `json:"phase"`
	Details []FieldError `json:"details"`
}

// Error summarizes the validation failure.
func (e *ValidationError) Error() string {
	if len(e.Details) == 0 {
		return "invalid work"
	}
	first := e.Details[0]
	return fmt.Sprintf("invalid work: %d problem(s); first at %s: %s", len(e.Details), first.Path, first.Message)
}

// AssetInfo is the approved catalog metadata the work validator
// needs. It is the work-owned port (internal/assets implements it);
// the work package never reads catalog files itself.
type AssetInfo struct {
	CatalogID   string
	Kind        string
	Width       int
	Height      int
	AspectRatio float64
}

// Catalog is the narrow catalog port used by validation: look up one
// approved asset by catalog ID.
type Catalog interface {
	Lookup(catalogID string) (AssetInfo, bool)
}

// CatalogForWork binds asset resolution to a work already checked by
// the caller. A plain catalog (including offline fixtures) stays usable.
func CatalogForWork(catalog Catalog, workID string) Catalog {
	if scoped, ok := catalog.(interface{ ForWork(string) Catalog }); ok {
		return scoped.ForWork(workID)
	}
	return catalog
}

// Validate checks a decoded WorkDefinition completely: schema
// version, required fields, IDs, counts, typed values, layout and
// element contracts, conditions, effects, worldbook entries and all
// internal references. When catalog is non-nil it also verifies that
// every referenced catalog asset exists with kind image and that scene
// aspect ratios match the approved background's intrinsic ratio.
//
// A nil catalog is structural-only validation, not a fully approved
// candidate: durable work acceptance must always use a real catalog.
//
// Validate also enforces the canonical serialized work bound: a
// definition whose marshaled JSON exceeds MaxWorkBytes is rejected
// with a single candidate_too_large error before any other semantic
// validation runs,
// so an over-limit candidate cannot be reported as a pile of
// unrelated problems.
//
// Empty authored collections are {} / [], never null: Validate
// rejects nil collections, and Decode rejects missing collection
// fields, so a definition that validates always round-trips through
// Marshal and Decode. Validate never normalizes a nil collection to
// an empty one; constructors and operations (T03/T04) must
// initialize collections explicitly.
func Validate(def *WorkDefinition, catalog Catalog) error {
	if def != nil {
		data, err := json.Marshal(def)
		if err != nil {
			return &ValidationError{Phase: PhaseCandidate, Details: []FieldError{{
				Path:    "$",
				Code:    CodeInvalidWork,
				Message: fmt.Sprintf("work definition cannot be serialized: %v", err),
			}}}
		}
		if len(data) > MaxWorkBytes {
			return &ValidationError{Phase: PhaseCandidate, Details: []FieldError{{
				Path:    "$",
				Code:    CodeCandidateTooLarge,
				Message: fmt.Sprintf("work definition is %d bytes, over the %d byte limit", len(data), MaxWorkBytes),
			}}}
		}
	}
	v := &validator{def: def, catalog: catalog}
	v.validate()
	if len(v.details) == 0 {
		return nil
	}
	return &ValidationError{Phase: PhaseCandidate, Details: v.details}
}

type validator struct {
	def     *WorkDefinition
	catalog Catalog
	details []FieldError
}

func (v *validator) add(path, code, format string, args ...any) {
	v.details = append(v.details, FieldError{
		Path:    path,
		Code:    code,
		Message: fmt.Sprintf(format, args...),
	})
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (v *validator) validate() {
	d := v.def
	if d == nil {
		v.add("$", CodeInvalidWork, "work definition is missing")
		return
	}
	if d.SchemaVersion != CurrentSchemaVersion {
		v.add("schemaVersion", CodeUnsupportedSchema, "unsupported schemaVersion %d; only %d is supported", d.SchemaVersion, CurrentSchemaVersion)
	}
	if d.Title == "" {
		v.add("title", CodeInvalidInput, "title must not be empty")
	} else if len(d.Title) > MaxNameLength {
		v.add("title", CodeInvalidInput, "title is over the %d character limit", MaxNameLength)
	}
	v.validateCharacters()
	v.validateOpening()
	v.validateVariables()
	v.validatePages()
	v.validateActions()
	v.validateWorldbook()
	v.validateAssets()
	if d.EntryPageID == "" {
		v.add("entryPageId", CodeInvalidInput, "entryPageId must not be empty")
	} else if _, ok := d.Pages[d.EntryPageID]; !ok {
		v.add("entryPageId", CodeInvalidReference, "entry page %q does not exist", d.EntryPageID)
	}
	if v.catalog != nil {
		v.validateCatalogRefs()
	}
}

func (v *validator) validateCharacters() {
	d := v.def
	if d.Characters == nil {
		v.add("characters", CodeInvalidInput, "characters must not be null")
	}
	if len(d.Characters) > MaxCharacters {
		v.add("characters", CodeInvalidInput, "%d characters exceed the limit of %d", len(d.Characters), MaxCharacters)
	}
	for _, id := range sortedKeys(d.Characters) {
		c := d.Characters[id]
		path := "characters." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid character id %q", id)
		}
		if c.Name == "" {
			v.add(path+".name", CodeInvalidInput, "name must not be empty")
		} else if len(c.Name) > MaxNameLength {
			v.add(path+".name", CodeInvalidInput, "name is over the %d character limit", MaxNameLength)
		}
		if c.Persona == "" {
			v.add(path+".persona", CodeInvalidInput, "persona must not be empty")
		} else if len(c.Persona) > MaxTextLength {
			v.add(path+".persona", CodeInvalidInput, "persona is over the %d character limit", MaxTextLength)
		}
		if c.AvatarAssetID != "" {
			if _, ok := d.Assets[c.AvatarAssetID]; !ok {
				v.add(path+".avatarAssetId", CodeInvalidReference, "avatar asset %q does not exist", c.AvatarAssetID)
			}
		}
	}
}

func (v *validator) validateOpening() {
	d := v.def
	if d.Opening.CharacterID == "" {
		v.add("opening.characterId", CodeInvalidInput, "characterId must not be empty")
	} else if _, ok := d.Characters[d.Opening.CharacterID]; !ok {
		v.add("opening.characterId", CodeInvalidReference, "opening character %q does not exist", d.Opening.CharacterID)
	}
	if d.Opening.Text == "" {
		v.add("opening.text", CodeInvalidInput, "text must not be empty")
	} else if len(d.Opening.Text) > MaxTextLength {
		v.add("opening.text", CodeInvalidInput, "text is over the %d character limit", MaxTextLength)
	}
}

func (v *validator) validateVariables() {
	d := v.def
	if d.Variables == nil {
		v.add("variables", CodeInvalidInput, "variables must not be null")
	}
	if len(d.Variables) > MaxVariables {
		v.add("variables", CodeInvalidInput, "%d variables exceed the limit of %d", len(d.Variables), MaxVariables)
	}
	for _, id := range sortedKeys(d.Variables) {
		vv := d.Variables[id]
		path := "variables." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid variable id %q", id)
		}
		if !vv.Type.Valid() {
			v.add(path+".type", CodeInvalidInput, "unsupported variable type %q", string(vv.Type))
			continue
		}
		if len(vv.Default) == 0 {
			v.add(path+".default", CodeInvalidInput, "default is required")
			continue
		}
		if _, err := TypedValue(vv.Default, vv.Type); err != nil {
			v.add(path+".default", CodeInvalidType, "default value is invalid: %v", err)
		}
	}
}

func (v *validator) validatePages() {
	d := v.def
	if d.Pages == nil {
		v.add("pages", CodeInvalidInput, "pages must not be null")
	}
	if len(d.Pages) > MaxPages {
		v.add("pages", CodeInvalidInput, "%d pages exceed the limit of %d", len(d.Pages), MaxPages)
	}
	for _, id := range sortedKeys(d.Pages) {
		p := d.Pages[id]
		path := "pages." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid page id %q", id)
		}
		if p.Title == "" {
			v.add(path+".title", CodeInvalidInput, "title must not be empty")
		} else if len(p.Title) > MaxNameLength {
			v.add(path+".title", CodeInvalidInput, "title is over the %d character limit", MaxNameLength)
		}
		v.validateLayout(path+".layout", p.Layout)
		v.validateElements(path+".elements", p.Layout.Kind, p.Elements)
	}
}

func (v *validator) validateLayout(path string, layout Layout) {
	desc, ok := FindLayout(layout.Kind)
	if !ok {
		v.add(path+".kind", CodeInvalidInput, "unsupported layout kind %q", string(layout.Kind))
		return
	}
	// Required fields.
	if layout.Kind == LayoutChat {
		if !layout.has("characterId") || layout.CharacterID == "" {
			v.add(path+".characterId", CodeInvalidElement, "characterId is required for chat layout")
		} else if _, ok := v.def.Characters[layout.CharacterID]; !ok {
			v.add(path+".characterId", CodeInvalidReference, "chat character %q does not exist", layout.CharacterID)
		} else if _, ok := v.def.Characters[v.def.Opening.CharacterID]; ok && layout.CharacterID != v.def.Opening.CharacterID {
			// D2 v0.1: one active dialogue character per play
			// session. Every chat layout binds the same character
			// as the opening; additional authored characters may
			// exist unused. The opening character is only compared
			// when it is itself valid, so a broken opening is
			// reported once, at opening.characterId.
			v.add(path+".characterId", CodeInvalidElement, "chat character %q does not match the opening character %q", layout.CharacterID, v.def.Opening.CharacterID)
		}
	}
	if layout.Kind == LayoutScene {
		if !layout.has("backgroundAssetId") || layout.BackgroundAssetID == "" {
			v.add(path+".backgroundAssetId", CodeInvalidElement, "backgroundAssetId is required for scene layout")
		} else if _, ok := v.def.Assets[layout.BackgroundAssetID]; !ok {
			v.add(path+".backgroundAssetId", CodeInvalidReference, "background asset %q does not exist", layout.BackgroundAssetID)
		}
		// A zero aspectRatio is indistinguishable from an absent one
		// in a value-based check, so both are reported as a geometry
		// error: the layout has no finite positive aspect ratio.
		if math.IsNaN(layout.AspectRatio) || math.IsInf(layout.AspectRatio, 0) || layout.AspectRatio <= 0 {
			v.add(path+".aspectRatio", CodeInvalidGeometry, "aspectRatio must be a finite positive number")
		}
	}
	// Forbidden fields.
	for _, field := range desc.ForbiddenFields {
		if layout.has(field) {
			v.add(path+"."+field, CodeInvalidElement, "field %q is not allowed for %s layout", field, string(layout.Kind))
		}
	}
}

func (v *validator) validateElements(path string, layoutKind LayoutKind, elements []Element) {
	if elements == nil {
		v.add(path, CodeInvalidInput, "elements must not be null")
	}
	if len(elements) > MaxElementsPerPage {
		v.add(path, CodeInvalidInput, "%d elements exceed the limit of %d per page", len(elements), MaxElementsPerPage)
	}
	seen := map[string]bool{}
	for i, e := range elements {
		ePath := fmt.Sprintf("%s[%d]", path, i)
		if !ValidID(e.ID) {
			v.add(ePath+".id", CodeInvalidInput, "invalid element id %q", e.ID)
		} else if seen[e.ID] {
			v.add(ePath+".id", CodeDuplicateKey, "duplicate element id %q in this page", e.ID)
		} else {
			seen[e.ID] = true
		}
		desc, ok := FindComponent(e.Kind)
		if !ok {
			v.add(ePath+".kind", CodeInvalidInput, "unsupported element kind %q", string(e.Kind))
			v.validateCondition(ePath+".visibleWhen", e.VisibleWhen)
			continue
		}
		// Fields that do not belong to this kind.
		allowed := desc.allowedFields()
		for _, field := range []string{"label", "actionId", "assetId", "alt", "text", "rect", "visibleWhen"} {
			if e.has(field) && !contains(allowed, field) {
				v.add(ePath+"."+field, CodeInvalidElement, "field %q is not allowed for %s elements", field, string(e.Kind))
			}
		}
		// Required fields.
		for _, field := range desc.RequiredFields {
			if !e.has(field) || isEmptyFieldValue(&e, field) {
				v.add(ePath+"."+field, CodeInvalidElement, "field %q is required for %s elements", field, string(e.Kind))
			}
		}
		// Length bounds on text fields.
		if len(e.Label) > MaxNameLength {
			v.add(ePath+".label", CodeInvalidInput, "label is over the %d character limit", MaxNameLength)
		}
		if len(e.Alt) > MaxTextLength {
			v.add(ePath+".alt", CodeInvalidInput, "alt is over the %d character limit", MaxTextLength)
		}
		if len(e.Text) > MaxTextLength {
			v.add(ePath+".text", CodeInvalidInput, "text is over the %d character limit", MaxTextLength)
		}
		// Placement rule for this kind in this layout.
		rule, supported := desc.RectRuleFor(layoutKind)
		if !supported {
			v.add(ePath+".kind", CodeInvalidElement, "%s elements are not supported in %s layout", string(e.Kind), string(layoutKind))
		} else {
			switch rule {
			case RectProhibited:
				if e.Rect != nil {
					v.add(ePath+".rect", CodeInvalidElement, "rect is not allowed for %s elements in %s layout", string(e.Kind), string(layoutKind))
				}
			case RectRequired:
				if e.Rect == nil {
					v.add(ePath+".rect", CodeInvalidElement, "rect is required for %s elements in %s layout", string(e.Kind), string(layoutKind))
				}
			}
		}
		if e.Rect != nil && !e.Rect.Valid() {
			v.add(ePath+".rect", CodeInvalidGeometry, "rect must have finite nonnegative x/y, positive width/height, and stay within the unit square")
		}
		// References.
		if e.ActionID != "" {
			if _, ok := v.def.Actions[e.ActionID]; !ok {
				v.add(ePath+".actionId", CodeInvalidReference, "action %q does not exist", e.ActionID)
			}
		}
		if e.AssetID != "" {
			if _, ok := v.def.Assets[e.AssetID]; !ok {
				v.add(ePath+".assetId", CodeInvalidReference, "asset %q does not exist", e.AssetID)
			}
		}
		v.validateCondition(ePath+".visibleWhen", e.VisibleWhen)
	}
}

func (v *validator) validateCondition(path string, cond *Condition) {
	if cond == nil {
		return
	}
	if cond.All == nil {
		v.add(path, CodeInvalidInput, "all must not be null")
		return
	}
	if len(cond.All) == 0 {
		v.add(path, CodeInvalidInput, "condition must have a nonempty all list")
		return
	}
	if len(cond.All) > MaxPredicatesPerCond {
		v.add(path, CodeInvalidInput, "%d predicates exceed the limit of %d", len(cond.All), MaxPredicatesPerCond)
	}
	for i, p := range cond.All {
		pPath := fmt.Sprintf("%s.all[%d]", path, i)
		if p.Variable == "" {
			v.add(pPath+".variable", CodeInvalidInput, "variable must not be empty")
			continue
		}
		vv, ok := v.def.Variables[p.Variable]
		if !ok {
			v.add(pPath+".variable", CodeInvalidReference, "variable %q is not declared", p.Variable)
			continue
		}
		if len(p.Equals) == 0 {
			v.add(pPath+".equals", CodeInvalidInput, "equals is required")
			continue
		}
		if _, err := TypedValue(p.Equals, vv.Type); err != nil {
			v.add(pPath+".equals", CodeInvalidType, "equals value is invalid for %s variable %q: %v", string(vv.Type), p.Variable, err)
		}
	}
}

func (v *validator) validateActions() {
	d := v.def
	if d.Actions == nil {
		v.add("actions", CodeInvalidInput, "actions must not be null")
	}
	if len(d.Actions) > MaxActions {
		v.add("actions", CodeInvalidInput, "%d actions exceed the limit of %d", len(d.Actions), MaxActions)
	}
	for _, id := range sortedKeys(d.Actions) {
		a := d.Actions[id]
		path := "actions." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid action id %q", id)
		}
		v.validateCondition(path+".when", a.When)
		if a.Effects == nil {
			v.add(path+".effects", CodeInvalidInput, "effects must not be null")
			continue
		}
		if len(a.Effects) == 0 {
			v.add(path+".effects", CodeInvalidInput, "effects must be a nonempty list")
			continue
		}
		if len(a.Effects) > MaxEffectsPerAction {
			v.add(path+".effects", CodeInvalidInput, "%d effects exceed the limit of %d", len(a.Effects), MaxEffectsPerAction)
		}
		for i, eff := range a.Effects {
			v.validateEffect(fmt.Sprintf("%s.effects[%d]", path, i), eff)
		}
	}
}

func (v *validator) validateEffect(path string, eff Effect) {
	desc, ok := FindEffect(eff.Kind)
	if !ok {
		v.add(path+".kind", CodeInvalidInput, "unsupported effect kind %q", string(eff.Kind))
		return
	}
	has := func(field string) bool {
		switch field {
		case "variable":
			return eff.Variable != ""
		case "value":
			return len(eff.Value) > 0
		case "pageId":
			return eff.PageID != ""
		case "text":
			return eff.Text != ""
		default:
			return false
		}
	}
	for _, field := range desc.RequiredFields {
		if !has(field) {
			v.add(path+"."+field, CodeInvalidElement, "field %q is required for %s effects", field, string(eff.Kind))
		}
	}
	for _, field := range desc.ForbiddenFields {
		if has(field) {
			v.add(path+"."+field, CodeInvalidElement, "field %q is not allowed for %s effects", field, string(eff.Kind))
		}
	}
	switch eff.Kind {
	case EffectSet:
		if eff.Variable == "" {
			return
		}
		vv, ok := v.def.Variables[eff.Variable]
		if !ok {
			v.add(path+".variable", CodeInvalidReference, "variable %q is not declared", eff.Variable)
			return
		}
		if len(eff.Value) == 0 {
			return
		}
		if _, err := TypedValue(eff.Value, vv.Type); err != nil {
			v.add(path+".value", CodeInvalidType, "value is invalid for %s variable %q: %v", string(vv.Type), eff.Variable, err)
		}
	case EffectNavigate:
		if eff.PageID == "" {
			return
		}
		if _, ok := v.def.Pages[eff.PageID]; !ok {
			v.add(path+".pageId", CodeInvalidReference, "page %q does not exist", eff.PageID)
		}
	case EffectNotify:
		if len(eff.Text) > MaxTextLength {
			v.add(path+".text", CodeInvalidInput, "text is over the %d character limit", MaxTextLength)
		}
	}
}

func (v *validator) validateWorldbook() {
	d := v.def
	if d.Worldbook == nil {
		v.add("worldbook", CodeInvalidInput, "worldbook must not be null")
	}
	if len(d.Worldbook) > MaxWorldbookEntries {
		v.add("worldbook", CodeInvalidInput, "%d entries exceed the limit of %d", len(d.Worldbook), MaxWorldbookEntries)
	}
	for _, id := range sortedKeys(d.Worldbook) {
		w := d.Worldbook[id]
		path := "worldbook." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid worldbook entry id %q", id)
		}
		if len(w.Keywords) == 0 {
			v.add(path+".keywords", CodeInvalidInput, "keywords must be a nonempty list")
		} else {
			if len(w.Keywords) > MaxKeywordsPerEntry {
				v.add(path+".keywords", CodeInvalidInput, "%d keywords exceed the limit of %d", len(w.Keywords), MaxKeywordsPerEntry)
			}
			for i, kw := range w.Keywords {
				if kw == "" {
					v.add(fmt.Sprintf("%s.keywords[%d]", path, i), CodeInvalidInput, "keyword must not be empty")
				} else if len(kw) > MaxKeywordLength {
					v.add(fmt.Sprintf("%s.keywords[%d]", path, i), CodeInvalidInput, "keyword is over the %d character limit", MaxKeywordLength)
				}
			}
		}
		v.validateCondition(path+".when", w.When)
		if w.Content == "" {
			v.add(path+".content", CodeInvalidInput, "content must not be empty")
		} else if len(w.Content) > MaxTextLength {
			v.add(path+".content", CodeInvalidInput, "content is over the %d character limit", MaxTextLength)
		}
	}
}

func (v *validator) validateAssets() {
	d := v.def
	if d.Assets == nil {
		v.add("assets", CodeInvalidInput, "assets must not be null")
	}
	if len(d.Assets) > MaxAssets {
		v.add("assets", CodeInvalidInput, "%d assets exceed the limit of %d", len(d.Assets), MaxAssets)
	}
	for _, id := range sortedKeys(d.Assets) {
		a := d.Assets[id]
		path := "assets." + id
		if !ValidID(id) {
			v.add(path, CodeInvalidInput, "invalid asset id %q", id)
		}
		if a.Kind != "image" {
			v.add(path+".kind", CodeInvalidInput, "unsupported asset kind %q; only image is supported", a.Kind)
		}
		if a.CatalogID == "" {
			v.add(path+".catalogId", CodeInvalidInput, "catalogId must not be empty")
		}
	}
}

// validateCatalogRefs verifies catalog-dependent references: every
// asset catalogId must resolve to an approved image asset, and scene
// aspect ratios must match the approved background's intrinsic ratio.
func (v *validator) validateCatalogRefs() {
	d := v.def
	for _, id := range sortedKeys(d.Assets) {
		a := d.Assets[id]
		if a.CatalogID == "" {
			continue
		}
		info, ok := v.catalog.Lookup(a.CatalogID)
		if !ok {
			v.add("assets."+id+".catalogId", CodeInvalidAsset, "catalog asset %q does not exist", a.CatalogID)
			continue
		}
		if info.Kind != "image" {
			v.add("assets."+id+".catalogId", CodeInvalidAsset, "catalog asset %q is kind %q, not image", a.CatalogID, info.Kind)
		}
	}
	for _, id := range sortedKeys(d.Pages) {
		p := d.Pages[id]
		if p.Layout.Kind != LayoutScene || p.Layout.BackgroundAssetID == "" {
			continue
		}
		ref, ok := d.Assets[p.Layout.BackgroundAssetID]
		if !ok || ref.CatalogID == "" {
			continue
		}
		info, ok := v.catalog.Lookup(ref.CatalogID)
		if !ok {
			continue
		}
		if info.AspectRatio <= 0 || p.Layout.AspectRatio <= 0 {
			continue
		}
		diff := math.Abs(p.Layout.AspectRatio-info.AspectRatio) / info.AspectRatio
		if diff > AspectRatioTolerance {
			v.add(fmt.Sprintf("pages.%s.layout.aspectRatio", id), CodeInvalidGeometry,
				"aspectRatio %v does not match the background asset intrinsic ratio %v within %.0f%%", p.Layout.AspectRatio, info.AspectRatio, AspectRatioTolerance*100)
		}
	}
}
