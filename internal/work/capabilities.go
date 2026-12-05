package work

// Capability descriptors are the authoritative, data-driven
// description of supported layouts, components, effects and variable
// types. The validator consults these descriptors, so the validator,
// the HTTP capability endpoint (T09) and the creator agent (T08) agree
// on the supported contract by construction. Adding a kind requires a
// descriptor, validation and tests; a new authored page using existing
// kinds requires data only.

// RectRule states how a rect field is treated for one kind in one
// layout.
type RectRule string

// Rect treatments.
const (
	// RectProhibited forbids positioned elements (chat flow).
	RectProhibited RectRule = "prohibited"
	// RectOptional allows flow or canvas placement (scene buttons).
	RectOptional RectRule = "optional"
	// RectRequired requires a normalized canvas rectangle.
	RectRequired RectRule = "required"
)

// LayoutCapability describes one supported page layout.
type LayoutCapability struct {
	Kind            string   `json:"kind"`
	Description     string   `json:"description"`
	RequiredFields  []string `json:"requiredFields"`
	ForbiddenFields []string `json:"forbiddenFields"`
	FlowOnly        bool     `json:"flowOnly"`
}

// ComponentLayoutRule states the rect treatment for one component
// kind in one layout.
type ComponentLayoutRule struct {
	Layout string   `json:"layout"`
	Rect   RectRule `json:"rect"`
}

// ComponentCapability describes one supported element kind: its
// fields, supported layouts, placement rules and interaction contract.
// Allowed fields are RequiredFields plus OptionalFields plus the
// common fields id, kind and visibleWhen.
type ComponentCapability struct {
	Kind           string                `json:"kind"`
	Description    string                `json:"description"`
	RequiredFields []string              `json:"requiredFields"`
	OptionalFields []string              `json:"optionalFields"`
	Interaction    string                `json:"interaction"`
	Layouts        []ComponentLayoutRule `json:"layouts"`
}

// EffectCapability describes one supported action effect kind.
type EffectCapability struct {
	Kind            string   `json:"kind"`
	Description     string   `json:"description"`
	RequiredFields  []string `json:"requiredFields"`
	ForbiddenFields []string `json:"forbiddenFields"`
}

// VariableTypeCapability describes one supported variable type.
type VariableTypeCapability struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// CapabilitySet is the frozen descriptor set for the current schema
// version.
type CapabilitySet struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Layouts       []LayoutCapability       `json:"layouts"`
	Components    []ComponentCapability    `json:"components"`
	Effects       []EffectCapability       `json:"effects"`
	VariableTypes []VariableTypeCapability `json:"variableTypes"`
}

// Capabilities returns the authoritative descriptor set.
func Capabilities() CapabilitySet {
	return CapabilitySet{
		SchemaVersion: CurrentSchemaVersion,
		Layouts: []LayoutCapability{
			{
				Kind:            string(LayoutChat),
				Description:     "Chat page: character binding, standard conversation feed and composer. Positioned elements are not allowed.",
				RequiredFields:  []string{"characterId"},
				ForbiddenFields: []string{"backgroundAssetId", "aspectRatio"},
				FlowOnly:        true,
			},
			{
				Kind:            string(LayoutScene),
				Description:     "Scene page: responsive background image with positioned elements and a flow action area.",
				RequiredFields:  []string{"backgroundAssetId", "aspectRatio"},
				ForbiddenFields: []string{"characterId"},
				FlowOnly:        false,
			},
		},
		Components: []ComponentCapability{
			{
				Kind:           string(ElementButton),
				Description:    "Interactive button that activates an action. Flow in chat; flow or canvas in scene.",
				RequiredFields: []string{"label", "actionId"},
				OptionalFields: []string{"rect"},
				Interaction:    "action",
				Layouts: []ComponentLayoutRule{
					{Layout: string(LayoutChat), Rect: RectProhibited},
					{Layout: string(LayoutScene), Rect: RectOptional},
				},
			},
			{
				Kind:           string(ElementHotspot),
				Description:    "Spatial hotspot over a scene background that activates an action. Scene canvas only.",
				RequiredFields: []string{"label", "actionId", "rect"},
				OptionalFields: []string{},
				Interaction:    "action",
				Layouts: []ComponentLayoutRule{
					{Layout: string(LayoutScene), Rect: RectRequired},
				},
			},
			{
				Kind:           string(ElementImage),
				Description:    "Display-only image from an approved asset. Flow in chat; canvas in scene.",
				RequiredFields: []string{"assetId"},
				OptionalFields: []string{"alt", "rect"},
				Interaction:    "display",
				Layouts: []ComponentLayoutRule{
					{Layout: string(LayoutChat), Rect: RectProhibited},
					{Layout: string(LayoutScene), Rect: RectRequired},
				},
			},
			{
				Kind:           string(ElementText),
				Description:    "Display-only text. Flow in chat; canvas in scene.",
				RequiredFields: []string{"text"},
				OptionalFields: []string{"rect"},
				Interaction:    "display",
				Layouts: []ComponentLayoutRule{
					{Layout: string(LayoutChat), Rect: RectProhibited},
					{Layout: string(LayoutScene), Rect: RectRequired},
				},
			},
		},
		Effects: []EffectCapability{
			{
				Kind:            string(EffectSet),
				Description:     "Assign a declared variable a typed value.",
				RequiredFields:  []string{"variable", "value"},
				ForbiddenFields: []string{"pageId", "text"},
			},
			{
				Kind:            string(EffectNavigate),
				Description:     "Select an existing page.",
				RequiredFields:  []string{"pageId"},
				ForbiddenFields: []string{"variable", "value", "text"},
			},
			{
				Kind:            string(EffectNotify),
				Description:     "Record player-visible feedback text.",
				RequiredFields:  []string{"text"},
				ForbiddenFields: []string{"variable", "value", "pageId"},
			},
		},
		VariableTypes: []VariableTypeCapability{
			{Type: string(VarBoolean), Description: "JSON true or false."},
			{Type: string(VarInteger), Description: "JSON number with an integral value inside the safe integer range."},
			{Type: string(VarNumber), Description: "Finite JSON number."},
			{Type: string(VarString), Description: "JSON string."},
		},
	}
}

// FindLayout returns the descriptor for a layout kind.
func FindLayout(kind LayoutKind) (LayoutCapability, bool) {
	for _, l := range Capabilities().Layouts {
		if l.Kind == string(kind) {
			return l, true
		}
	}
	return LayoutCapability{}, false
}

// FindComponent returns the descriptor for an element kind.
func FindComponent(kind ElementKind) (ComponentCapability, bool) {
	for _, c := range Capabilities().Components {
		if c.Kind == string(kind) {
			return c, true
		}
	}
	return ComponentCapability{}, false
}

// RectRuleFor returns the rect treatment for a component kind in a
// layout, and whether that combination is supported at all.
func (c ComponentCapability) RectRuleFor(layout LayoutKind) (RectRule, bool) {
	for _, r := range c.Layouts {
		if r.Layout == string(layout) {
			return r.Rect, true
		}
	}
	return "", false
}

// FindEffect returns the descriptor for an effect kind.
func FindEffect(kind EffectKind) (EffectCapability, bool) {
	for _, e := range Capabilities().Effects {
		if e.Kind == string(kind) {
			return e, true
		}
	}
	return EffectCapability{}, false
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// allowedFields returns the full field set for a component kind:
// required plus optional plus the common id, kind and visibleWhen.
func (c ComponentCapability) allowedFields() []string {
	fields := []string{"id", "kind", "visibleWhen"}
	fields = append(fields, c.RequiredFields...)
	fields = append(fields, c.OptionalFields...)
	return fields
}

// isEmptyFieldValue reports whether a named element field carries a
// zero value (empty string, nil rect, nil condition).
func isEmptyFieldValue(e *Element, field string) bool {
	switch field {
	case "label":
		return e.Label == ""
	case "actionId":
		return e.ActionID == ""
	case "assetId":
		return e.AssetID == ""
	case "alt":
		return e.Alt == ""
	case "text":
		return e.Text == ""
	case "rect":
		return e.Rect == nil
	case "visibleWhen":
		return e.VisibleWhen == nil
	default:
		return true
	}
}
