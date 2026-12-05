package player

import (
	"github.com/rynvaro/loreframe/internal/work"
)

// PageView is a display-safe read projection of one page and one
// coherent state snapshot (D3 section 6). It is a transient
// projection, not a domain entity or a second state store. Hidden
// elements are omitted entirely, including their content; actionId
// is never exposed, even for visible interactive elements; the
// server resolves element bindings from the pinned definition.
//
// Assets carries resolved display-safe asset references for the IDs
// the view exposes, keyed by work-local asset ID. It holds catalog
// metadata only, never filesystem paths. Character carries the chat
// character's display data when the page uses a chat layout.
//
// RevisionID is the committed revision the view projects; it is
// omitted for unsaved candidates (manual and proposal previews),
// where the preview envelope's source identity is the explicit
// source (D7 section 7). A player/saved view always carries it.
type PageView struct {
	SchemaVersion int                     `json:"schemaVersion"`
	RevisionID    string                  `json:"revisionId,omitempty"`
	StateSequence int64                   `json:"stateSequence"`
	Page          PageViewPage            `json:"page"`
	Assets        map[string]AssetDisplay `json:"assets,omitempty"`
	Character     *CharacterDisplay       `json:"character,omitempty"`
}

// AssetDisplay is one resolved display-safe asset reference: the
// approved catalog identity and intrinsic geometry. No path or
// location is exposed.
type AssetDisplay struct {
	CatalogID   string  `json:"catalogId"`
	Kind        string  `json:"kind"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	AspectRatio float64 `json:"aspectRatio"`
}

// CharacterDisplay is the display data of a chat character: name
// and avatar reference. Persona instructions are never exposed.
type CharacterDisplay struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	AvatarAssetID string `json:"avatarAssetId,omitempty"`
}

// PageViewPage is one projected page.
type PageViewPage struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Layout   LayoutDisplay `json:"layout"`
	Elements []ViewElement `json:"elements"`
}

// LayoutDisplay is the projected layout configuration. Only the
// fields of the layout kind are present.
type LayoutDisplay struct {
	Kind              string  `json:"kind"`
	CharacterID       string  `json:"characterId,omitempty"`
	BackgroundAssetID string  `json:"backgroundAssetId,omitempty"`
	AspectRatio       float64 `json:"aspectRatio,omitempty"`
}

// ViewElement is one projected element. Visible is always true:
// hidden elements are omitted, never projected as hidden. Enabled
// is present only for interactive kinds (button, hotspot); it is
// derived from visibility and the referenced Action.when. Rect,
// AssetID, Alt and Text are present only when the authored element
// carries them. ActionID is never present.
type ViewElement struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Label   string     `json:"label,omitempty"`
	Rect    *work.Rect `json:"rect,omitempty"`
	AssetID string     `json:"assetId,omitempty"`
	Alt     string     `json:"alt,omitempty"`
	Text    string     `json:"text,omitempty"`
	Visible bool       `json:"visible"`
	Enabled *bool      `json:"enabled,omitempty"`
}

// clone returns an owned copy of the view.
func (v *PageView) clone() *PageView {
	if v == nil {
		return nil
	}
	out := *v
	out.Page.Elements = make([]ViewElement, len(v.Page.Elements))
	for i, e := range v.Page.Elements {
		out.Page.Elements[i] = e
		if e.Rect != nil {
			r := *e.Rect
			out.Page.Elements[i].Rect = &r
		}
		if e.Enabled != nil {
			enabled := *e.Enabled
			out.Page.Elements[i].Enabled = &enabled
		}
	}
	if v.Assets != nil {
		out.Assets = make(map[string]AssetDisplay, len(v.Assets))
		for k, a := range v.Assets {
			out.Assets[k] = a
		}
	}
	if v.Character != nil {
		c := *v.Character
		out.Character = &c
	}
	return &out
}

// isInteractive reports whether an element kind is an interactive
// target: button and hotspot share the same action semantics.
func isInteractive(kind work.ElementKind) bool {
	return kind == work.ElementButton || kind == work.ElementHotspot
}

// elementVisible evaluates an element's visibleWhen against the
// state. A missing condition is true. An evaluation error means
// the pinned definition or the authoritative state is corrupt, so
// it is an execution failure, not a hidden element.
func elementVisible(def *work.WorkDefinition, el *work.Element, values map[string]any) (bool, error) {
	visible, err := work.Evaluate(el.VisibleWhen, def.Variables, values)
	if err != nil {
		return false, errCandidate(CodeExecutionFailed, "element %q visibility cannot be evaluated: %v", el.ID, err)
	}
	return visible, nil
}

// actionEnabled evaluates an action's when condition against the
// state. A missing condition is true. The action must exist; a
// dangling action reference is an invalid action.
func actionEnabled(def *work.WorkDefinition, actionID string, values map[string]any) (bool, error) {
	action, ok := def.Actions[actionID]
	if !ok {
		return false, errOperation(CodeInvalidAction, "action %q does not exist", actionID)
	}
	enabled, err := work.Evaluate(action.When, def.Variables, values)
	if err != nil {
		return false, errCandidate(CodeExecutionFailed, "action %q condition cannot be evaluated: %v", actionID, err)
	}
	return enabled, nil
}

// resolveAsset resolves one work-local asset ID to its display-safe
// reference. A page or definition that references an asset
// requires a catalog: with a nil catalog the view fails with
// execution_failed instead of silently omitting the asset
// metadata. A provided catalog must resolve every exposed asset,
// so a missing approved asset fails clearly instead of exposing a
// misleading interactive target over missing art.
func resolveAsset(def *work.WorkDefinition, catalog work.Catalog, assets map[string]AssetDisplay, assetID string) error {
	if catalog == nil {
		return errCandidate(CodeExecutionFailed, "asset %q cannot be resolved without a catalog", assetID)
	}
	if _, ok := assets[assetID]; ok {
		return nil
	}
	ref, ok := def.Assets[assetID]
	if !ok {
		return errOperation(CodeInvalidAction, "asset %q does not exist", assetID)
	}
	info, ok := catalog.Lookup(ref.CatalogID)
	if !ok {
		return errCandidate(CodeExecutionFailed, "asset %q is not approved in the catalog", assetID)
	}
	assets[assetID] = AssetDisplay{
		CatalogID:   info.CatalogID,
		Kind:        info.Kind,
		Width:       info.Width,
		Height:      info.Height,
		AspectRatio: info.AspectRatio,
	}
	return nil
}

// BuildPageView derives the PageView for one page of a pinned
// definition at one coherent state snapshot. The server always
// re-evaluates visibility and enabled state from the authoritative
// snapshot; no previously returned view is trusted.
//
// The definition must be valid (use work.Validate first) and the
// state must carry canonical typed values for every declared
// variable. A page that does not exist, a missing chat character,
// an unresolvable asset or an unevaluatable condition is an error.
func BuildPageView(def *work.WorkDefinition, revisionID, pageID string, state GameState, catalog work.Catalog) (*PageView, error) {
	if def == nil {
		return nil, errCandidate(CodeExecutionFailed, "definition is required")
	}
	page, ok := def.Pages[pageID]
	if !ok {
		return nil, errOperation(CodeInvalidElement, "page %q does not exist", pageID)
	}
	view := &PageView{
		SchemaVersion: def.SchemaVersion,
		RevisionID:    revisionID,
		StateSequence: state.StateSequence,
		Page: PageViewPage{
			ID:    pageID,
			Title: page.Title,
			Layout: LayoutDisplay{
				Kind:              string(page.Layout.Kind),
				CharacterID:       page.Layout.CharacterID,
				BackgroundAssetID: page.Layout.BackgroundAssetID,
				AspectRatio:       page.Layout.AspectRatio,
			},
			Elements: []ViewElement{},
		},
	}
	assets := make(map[string]AssetDisplay)
	if page.Layout.Kind == work.LayoutChat {
		character, ok := def.Characters[page.Layout.CharacterID]
		if !ok {
			return nil, errOperation(CodeInvalidAction, "character %q does not exist", page.Layout.CharacterID)
		}
		view.Character = &CharacterDisplay{
			ID:            page.Layout.CharacterID,
			Name:          character.Name,
			AvatarAssetID: character.AvatarAssetID,
		}
		if character.AvatarAssetID != "" {
			if err := resolveAsset(def, catalog, assets, character.AvatarAssetID); err != nil {
				return nil, err
			}
		}
	}
	if page.Layout.Kind == work.LayoutScene && page.Layout.BackgroundAssetID != "" {
		if err := resolveAsset(def, catalog, assets, page.Layout.BackgroundAssetID); err != nil {
			return nil, err
		}
	}
	for i := range page.Elements {
		el := &page.Elements[i]
		visible, err := elementVisible(def, el, state.Values)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		ve := ViewElement{
			ID:      el.ID,
			Kind:    string(el.Kind),
			Label:   el.Label,
			AssetID: el.AssetID,
			Alt:     el.Alt,
			Text:    el.Text,
			Visible: true,
		}
		if el.Rect != nil {
			r := *el.Rect
			ve.Rect = &r
		}
		if el.AssetID != "" {
			if err := resolveAsset(def, catalog, assets, el.AssetID); err != nil {
				return nil, err
			}
		}
		if isInteractive(el.Kind) {
			enabled, err := actionEnabled(def, el.ActionID, state.Values)
			if err != nil {
				return nil, err
			}
			ve.Enabled = &enabled
		}
		view.Page.Elements = append(view.Page.Elements, ve)
	}
	if len(assets) > 0 {
		view.Assets = assets
	}
	return view, nil
}
