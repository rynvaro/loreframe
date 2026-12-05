package work

import (
	"fmt"
	"sort"
)

// Strict decoding is the decode boundary of the work contract: every
// authored type decodes through strictObject (decode.go), which
// enforces exact case-sensitive known fields and rejects null values.
// Kind-specific field compatibility is enforced here, at decode time,
// so a forbidden field is rejected even when it carries a zero value
// (for example "aspectRatio": 0 on a chat layout or "actionId": "" on
// an image element). Collection fields are required on the wire: an
// empty authored collection is {} or [], never null or absent, and
// WorldbookEntry.enabled must be explicit, so a decoded definition
// always marshals back to a document that decodes. Required-field
// presence and all other semantic checks stay in Validate, which is
// purely value-based: decoded-and-mutated, programmatically
// constructed and round-tripped objects share one validator contract,
// with no presence tracking anywhere.

func (d *WorkDefinition) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data,
		"schemaVersion", "title", "characters", "opening", "entryPageId",
		"variables", "pages", "actions", "worldbook", "assets")
	if err != nil {
		return err
	}
	// Collection fields are required on the wire (see the package
	// note above): an omitted or null collection must not decode
	// into a nil map that later marshals as null.
	for _, name := range []string{"characters", "variables", "pages", "actions", "worldbook", "assets"} {
		if err := requireField(fields, name); err != nil {
			return err
		}
	}
	if _, err := decodeField(fields, "schemaVersion", &d.SchemaVersion); err != nil {
		return err
	}
	if _, err := decodeField(fields, "title", &d.Title); err != nil {
		return err
	}
	if _, err := decodeField(fields, "characters", &d.Characters); err != nil {
		return err
	}
	if _, err := decodeField(fields, "opening", &d.Opening); err != nil {
		return err
	}
	if _, err := decodeField(fields, "entryPageId", &d.EntryPageID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "variables", &d.Variables); err != nil {
		return err
	}
	if _, err := decodeField(fields, "pages", &d.Pages); err != nil {
		return err
	}
	if _, err := decodeField(fields, "actions", &d.Actions); err != nil {
		return err
	}
	if _, err := decodeField(fields, "worldbook", &d.Worldbook); err != nil {
		return err
	}
	if _, err := decodeField(fields, "assets", &d.Assets); err != nil {
		return err
	}
	return nil
}

func (c *Character) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "name", "persona", "avatarAssetId")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "name", &c.Name); err != nil {
		return err
	}
	if _, err := decodeField(fields, "persona", &c.Persona); err != nil {
		return err
	}
	if _, err := decodeField(fields, "avatarAssetId", &c.AvatarAssetID); err != nil {
		return err
	}
	return nil
}

func (o *Opening) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "characterId", "text")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "characterId", &o.CharacterID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "text", &o.Text); err != nil {
		return err
	}
	return nil
}

func (p *Page) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "title", "layout", "elements")
	if err != nil {
		return err
	}
	if err := requireField(fields, "elements"); err != nil {
		return err
	}
	if _, err := decodeField(fields, "title", &p.Title); err != nil {
		return err
	}
	if _, err := decodeField(fields, "layout", &p.Layout); err != nil {
		return err
	}
	if _, err := decodeField(fields, "elements", &p.Elements); err != nil {
		return err
	}
	return nil
}

func (l *Layout) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "kind", "characterId", "backgroundAssetId", "aspectRatio")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "kind", &l.Kind); err != nil {
		return err
	}
	if _, err := decodeField(fields, "characterId", &l.CharacterID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "backgroundAssetId", &l.BackgroundAssetID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "aspectRatio", &l.AspectRatio); err != nil {
		return err
	}
	if desc, ok := FindLayout(l.Kind); ok {
		for _, field := range desc.ForbiddenFields {
			if _, present := fields[field]; present {
				return fmt.Errorf("field %q is not allowed for %s layout", field, string(l.Kind))
			}
		}
	}
	return nil
}

func (e *Element) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data,
		"id", "kind", "label", "actionId", "assetId", "alt", "text", "rect", "visibleWhen")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "id", &e.ID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "kind", &e.Kind); err != nil {
		return err
	}
	if _, err := decodeField(fields, "label", &e.Label); err != nil {
		return err
	}
	if _, err := decodeField(fields, "actionId", &e.ActionID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "assetId", &e.AssetID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "alt", &e.Alt); err != nil {
		return err
	}
	if _, err := decodeField(fields, "text", &e.Text); err != nil {
		return err
	}
	if _, err := decodeField(fields, "rect", &e.Rect); err != nil {
		return err
	}
	if _, err := decodeField(fields, "visibleWhen", &e.VisibleWhen); err != nil {
		return err
	}
	if desc, ok := FindComponent(e.Kind); ok {
		allowed := desc.allowedFields()
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if !contains(allowed, name) {
				return fmt.Errorf("field %q is not allowed for %s elements", name, string(e.Kind))
			}
		}
	}
	return nil
}

func (r *Rect) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "x", "y", "width", "height")
	if err != nil {
		return err
	}
	// All four coordinates are required: a missing coordinate is
	// indistinguishable from zero, and zero is a meaningful value.
	for _, name := range []string{"x", "y", "width", "height"} {
		if err := requireField(fields, name); err != nil {
			return err
		}
	}
	if _, err := decodeField(fields, "x", &r.X); err != nil {
		return err
	}
	if _, err := decodeField(fields, "y", &r.Y); err != nil {
		return err
	}
	if _, err := decodeField(fields, "width", &r.Width); err != nil {
		return err
	}
	if _, err := decodeField(fields, "height", &r.Height); err != nil {
		return err
	}
	return nil
}

func (c *Condition) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "all")
	if err != nil {
		return err
	}
	if err := requireField(fields, "all"); err != nil {
		return err
	}
	if _, err := decodeField(fields, "all", &c.All); err != nil {
		return err
	}
	return nil
}

func (p *Predicate) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "variable", "equals")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "variable", &p.Variable); err != nil {
		return err
	}
	if _, err := decodeField(fields, "equals", &p.Equals); err != nil {
		return err
	}
	return nil
}

func (e *Effect) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "kind", "variable", "value", "pageId", "text")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "kind", &e.Kind); err != nil {
		return err
	}
	if _, err := decodeField(fields, "variable", &e.Variable); err != nil {
		return err
	}
	if _, err := decodeField(fields, "value", &e.Value); err != nil {
		return err
	}
	if _, err := decodeField(fields, "pageId", &e.PageID); err != nil {
		return err
	}
	if _, err := decodeField(fields, "text", &e.Text); err != nil {
		return err
	}
	if desc, ok := FindEffect(e.Kind); ok {
		for _, field := range desc.ForbiddenFields {
			if _, present := fields[field]; present {
				return fmt.Errorf("field %q is not allowed for %s effects", field, string(e.Kind))
			}
		}
	}
	return nil
}

func (a *Action) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "when", "effects")
	if err != nil {
		return err
	}
	if err := requireField(fields, "effects"); err != nil {
		return err
	}
	if _, err := decodeField(fields, "when", &a.When); err != nil {
		return err
	}
	if _, err := decodeField(fields, "effects", &a.Effects); err != nil {
		return err
	}
	return nil
}

func (w *WorldbookEntry) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "enabled", "keywords", "when", "content")
	if err != nil {
		return err
	}
	// enabled must be explicit: false is a valid authored value,
	// and a missing key must not be equivalent to an authored false.
	if err := requireField(fields, "enabled"); err != nil {
		return err
	}
	if _, err := decodeField(fields, "enabled", &w.Enabled); err != nil {
		return err
	}
	if _, err := decodeField(fields, "keywords", &w.Keywords); err != nil {
		return err
	}
	if _, err := decodeField(fields, "when", &w.When); err != nil {
		return err
	}
	if _, err := decodeField(fields, "content", &w.Content); err != nil {
		return err
	}
	return nil
}

func (a *AssetRef) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "kind", "catalogId")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "kind", &a.Kind); err != nil {
		return err
	}
	if _, err := decodeField(fields, "catalogId", &a.CatalogID); err != nil {
		return err
	}
	return nil
}

func (v *Variable) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "type", "default")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "type", &v.Type); err != nil {
		return err
	}
	if _, err := decodeField(fields, "default", &v.Default); err != nil {
		return err
	}
	return nil
}
