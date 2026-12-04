// Package work owns the authored work domain model: the canonical
// WorkDefinition JSON contract, strict decoding, typed conditions,
// layout/component/effect capability descriptors and complete reference
// validation.
//
// The package has no SQLite, HTTP or Axiom dependency. It defines the
// narrow catalog port (Catalog) that the asset catalog implements; the
// work validator consults the catalog for approved asset identity and
// geometry, but never reads files itself.
//
// The contract is defined by docs/domain-model.md (D2), docs/design/
// renderer.md (D3) and docs/design/persistence-api.md (D7). The valid
// Quiet Bookshop fixture lives in testdata/works/quiet-bookshop/;
// additional valid and invalid fixtures live in testdata/ next to the
// tests.
package work

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// CurrentSchemaVersion is the only accepted WorkDefinition schema version.
// schemaVersion identifies the data format, not a revision.
const CurrentSchemaVersion = 1

// MaxWorkBytes bounds a single WorkDefinition or candidate document
// (D7 resource bounds: 256 KiB each).
const MaxWorkBytes = 256 * 1024

// MaxSafeInteger is the largest integer representable exactly across
// JSON, Go and JavaScript (2^53 - 1). Integers outside this range are
// rejected.
const MaxSafeInteger = 9007199254740991

// AspectRatioTolerance is the maximum relative difference allowed
// between a scene layout aspectRatio and the approved background
// asset's intrinsic ratio.
const AspectRatioTolerance = 0.01

// Resource count limits bound a single WorkDefinition. They are
// implementation choices, not design limits; a work that exceeds them
// is rejected rather than silently truncated.
const (
	MaxCharacters        = 32
	MaxPages             = 64
	MaxElementsPerPage   = 64
	MaxActions           = 128
	MaxVariables         = 128
	MaxWorldbookEntries  = 128
	MaxAssets            = 128
	MaxKeywordsPerEntry  = 32
	MaxKeywordLength     = 64
	MaxIDLength          = 64
	MaxNameLength        = 128
	MaxTextLength        = 4096
	MaxEffectsPerAction  = 64
	MaxPredicatesPerCond = 64
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidID reports whether id is a usable resource ID: nonempty, at most
// MaxIDLength characters, ASCII letters, digits, underscore or hyphen,
// starting with a letter or digit.
func ValidID(id string) bool {
	return len(id) > 0 && len(id) <= MaxIDLength && idPattern.MatchString(id)
}

// VarType is a declared variable type. Supported scalar types are
// boolean, integer, number and string. There is no implicit coercion,
// null, nested object or undeclared variable.
type VarType string

// Declared variable types.
const (
	VarBoolean VarType = "boolean"
	VarInteger VarType = "integer"
	VarNumber  VarType = "number"
	VarString  VarType = "string"
)

// Valid reports whether t is a supported variable type.
func (t VarType) Valid() bool {
	switch t {
	case VarBoolean, VarInteger, VarNumber, VarString:
		return true
	default:
		return false
	}
}

// Variable declares one game variable: its allowed type and default.
// Default is raw JSON; TypedValue parses it against Type after decode.
type Variable struct {
	Type    VarType         `json:"type"`
	Default json.RawMessage `json:"default"`
}

// TypedValue parses raw JSON against a declared variable type and
// returns the canonical Go value: bool, int64, float64 or string.
// It rejects null, wrong JSON types, non-finite numbers and integers
// outside the safe integer range.
func TypedValue(raw json.RawMessage, typ VarType) (any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("value is missing")
	}
	if trimmed == "null" {
		return nil, fmt.Errorf("value must not be null")
	}
	switch typ {
	case VarBoolean:
		if trimmed != "true" && trimmed != "false" {
			return nil, fmt.Errorf("value %s is not a boolean", trimmed)
		}
		return trimmed == "true", nil
	case VarString:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("value is not a string: %v", err)
		}
		return s, nil
	case VarInteger:
		f, err := parseJSONNumber(raw)
		if err != nil {
			return nil, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
			return nil, fmt.Errorf("value %s is not an integer", trimmed)
		}
		if f > MaxSafeInteger || f < -MaxSafeInteger {
			return nil, fmt.Errorf("integer %s is outside the safe integer range", trimmed)
		}
		return int64(f), nil
	case VarNumber:
		f, err := parseJSONNumber(raw)
		if err != nil {
			return nil, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("number %s is not finite", trimmed)
		}
		return f, nil
	default:
		return nil, fmt.Errorf("unknown variable type %q", string(typ))
	}
}

// parseJSONNumber parses raw as one JSON number. It rejects non-number
// JSON and numbers that overflow float64. A quoted string is not a
// number, even if its contents look numeric.
func parseJSONNumber(raw json.RawMessage) (float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0, fmt.Errorf("value is not a number")
	}
	c := trimmed[0]
	if !(c == '-' || (c >= '0' && c <= '9')) {
		return 0, fmt.Errorf("value is not a number")
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&n); err != nil {
		return 0, fmt.Errorf("value is not a number: %v", err)
	}
	f, err := n.Float64()
	if err != nil {
		return 0, fmt.Errorf("number %s is out of range", n.String())
	}
	return f, nil
}

// DefaultValue returns the canonical Go value of the variable default.
func (v Variable) DefaultValue() (any, error) {
	return TypedValue(v.Default, v.Type)
}

// Rect is a normalized scene rectangle: x and y are nonnegative,
// width and height are positive, and x+width and y+height do not
// exceed 1. Coordinates are relative to the displayed scene image.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Valid reports whether the rectangle satisfies the normalized
// geometry rules with finite coordinates.
func (r Rect) Valid() bool {
	for _, v := range []float64{r.X, r.Y, r.Width, r.Height} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return r.X >= 0 && r.Y >= 0 && r.Width > 0 && r.Height > 0 &&
		r.X+r.Width <= 1 && r.Y+r.Height <= 1
}

// Predicate is one typed equality check over a declared variable.
// Equals is raw JSON; it is parsed against the variable's declared
// type during validation and evaluation. Equality is type-aware and
// never coerces strings or booleans.
type Predicate struct {
	Variable string          `json:"variable"`
	Equals   json.RawMessage `json:"equals"`
}

// Condition is a conjunction of typed equality predicates. A nil
// Condition is true; a present Condition requires a nonempty list.
type Condition struct {
	All []Predicate `json:"all"`
}

// Character defines durable authored persona data.
type Character struct {
	Name          string `json:"name"`
	Persona       string `json:"persona"`
	AvatarAssetID string `json:"avatarAssetId,omitempty"`
}

// Opening is authored text attributed to a character. It is content
// shown in the UI and provided as context data, not a fabricated
// model reply.
type Opening struct {
	CharacterID string `json:"characterId"`
	Text        string `json:"text"`
}

// LayoutKind is a page layout kind.
type LayoutKind string

// Supported page layouts.
const (
	LayoutChat  LayoutKind = "chat"
	LayoutScene LayoutKind = "scene"
)

// Layout describes a page's overall presentation. Chat binds a
// character and supplies the standard feed and composer; scene shows a
// background image with positioned elements. Which fields are allowed
// depends on Kind; see the capability descriptors.
type Layout struct {
	Kind              LayoutKind `json:"kind"`
	CharacterID       string     `json:"characterId,omitempty"`
	BackgroundAssetID string     `json:"backgroundAssetId,omitempty"`
	AspectRatio       float64    `json:"aspectRatio,omitempty"`

	present map[string]bool
}

// UnmarshalJSON decodes the layout strictly and records which fields
// were present, so validation can reject fields that do not belong to
// the layout kind even when they carry a zero value.
func (l *Layout) UnmarshalJSON(data []byte) error {
	type layoutAlias Layout
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var a layoutAlias
	if err := dec.Decode(&a); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*l = Layout(a)
	l.present = make(map[string]bool, len(keys))
	for k := range keys {
		l.present[k] = true
	}
	return nil
}

// has reports whether the named JSON field was present. When the
// Layout was built in Go code rather than decoded from JSON, present
// is nil and presence is derived from the field value instead, so
// Validate also accepts programmatically built definitions.
func (l *Layout) has(field string) bool {
	if l.present != nil {
		return l.present[field]
	}
	switch field {
	case "kind":
		return l.Kind != ""
	case "characterId":
		return l.CharacterID != ""
	case "backgroundAssetId":
		return l.BackgroundAssetID != ""
	case "aspectRatio":
		return l.AspectRatio != 0
	default:
		return false
	}
}

// ElementKind is an authored element kind.
type ElementKind string

// Supported element kinds.
const (
	ElementButton  ElementKind = "button"
	ElementHotspot ElementKind = "hotspot"
	ElementImage   ElementKind = "image"
	ElementText    ElementKind = "text"
)

// Element is one authored instance of a platform component kind.
// Which fields are allowed depends on Kind and the page layout; see
// the capability descriptors. Text and image never accept actionId.
type Element struct {
	ID          string      `json:"id"`
	Kind        ElementKind `json:"kind"`
	Label       string      `json:"label,omitempty"`
	ActionID    string      `json:"actionId,omitempty"`
	AssetID     string      `json:"assetId,omitempty"`
	Alt         string      `json:"alt,omitempty"`
	Text        string      `json:"text,omitempty"`
	Rect        *Rect       `json:"rect,omitempty"`
	VisibleWhen *Condition  `json:"visibleWhen,omitempty"`

	present map[string]bool
}

// UnmarshalJSON decodes the element strictly and records which fields
// were present, so validation can reject fields that do not belong to
// the element kind even when they carry a zero value.
func (e *Element) UnmarshalJSON(data []byte) error {
	type elementAlias Element
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var a elementAlias
	if err := dec.Decode(&a); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*e = Element(a)
	e.present = make(map[string]bool, len(keys))
	for k := range keys {
		e.present[k] = true
	}
	return nil
}

// has reports whether the named JSON field was present. When the
// Element was built in Go code rather than decoded from JSON,
// present is nil and presence is derived from the field value
// instead, so Validate also accepts programmatically built
// definitions.
func (e *Element) has(field string) bool {
	if e.present != nil {
		return e.present[field]
	}
	switch field {
	case "id":
		return e.ID != ""
	case "kind":
		return e.Kind != ""
	case "label":
		return e.Label != ""
	case "actionId":
		return e.ActionID != ""
	case "assetId":
		return e.AssetID != ""
	case "alt":
		return e.Alt != ""
	case "text":
		return e.Text != ""
	case "rect":
		return e.Rect != nil
	case "visibleWhen":
		return e.VisibleWhen != nil
	default:
		return false
	}
}

// Page is an authored resource with one Layout and an ordered
// collection of Elements. Elements are ordered with stable page-local
// IDs; never use array indices as identity.
type Page struct {
	Title    string    `json:"title"`
	Layout   Layout    `json:"layout"`
	Elements []Element `json:"elements"`
}

// EffectKind is a typed action effect kind.
type EffectKind string

// Supported effect kinds.
const (
	EffectSet      EffectKind = "set"
	EffectNavigate EffectKind = "navigate"
	EffectNotify   EffectKind = "notify"
)

// Effect is one platform-defined executable primitive. Its typed
// arguments depend on Kind; see the capability descriptors.
type Effect struct {
	Kind     EffectKind      `json:"kind"`
	Variable string          `json:"variable,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	PageID   string          `json:"pageId,omitempty"`
	Text     string          `json:"text,omitempty"`
}

// Action is an independently authored behavior with an optional
// condition and an ordered, nonempty list of effects.
type Action struct {
	When    *Condition `json:"when,omitempty"`
	Effects []Effect   `json:"effects"`
}

// WorldbookEntry is one conditional supplemental knowledge entry.
// Matching requires the entry to be enabled, a keyword match against
// the raw player input and all state predicates to pass.
type WorldbookEntry struct {
	Enabled  bool       `json:"enabled"`
	Keywords []string   `json:"keywords"`
	When     *Condition `json:"when,omitempty"`
	Content  string     `json:"content"`
}

// AssetRef is a work-local asset reference. Assets use work-local keys
// that reference approved immutable catalog IDs, never authored
// filesystem paths.
type AssetRef struct {
	Kind      string `json:"kind"`
	CatalogID string `json:"catalogId"`
}

// WorkDefinition is the versioned authored data of one work revision.
// Map keys are resource IDs; mapped values do not duplicate the ID.
// Elements use an explicit id in the ordered array.
type WorkDefinition struct {
	SchemaVersion int                       `json:"schemaVersion"`
	Title         string                    `json:"title"`
	Characters    map[string]Character      `json:"characters"`
	Opening       Opening                   `json:"opening"`
	EntryPageID   string                    `json:"entryPageId"`
	Variables     map[string]Variable       `json:"variables"`
	Pages         map[string]Page           `json:"pages"`
	Actions       map[string]Action         `json:"actions"`
	Worldbook     map[string]WorldbookEntry `json:"worldbook"`
	Assets        map[string]AssetRef       `json:"assets"`
}

// DefaultValues builds the initial game state from the variable
// defaults. It requires the definition to be valid; use Validate
// first.
func (d *WorkDefinition) DefaultValues() (map[string]any, error) {
	values := make(map[string]any, len(d.Variables))
	for id, v := range d.Variables {
		value, err := v.DefaultValue()
		if err != nil {
			return nil, fmt.Errorf("variable %s: %w", strconv.Quote(id), err)
		}
		values[id] = value
	}
	return values, nil
}
