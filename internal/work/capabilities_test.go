package work

import (
	"encoding/json"
	"testing"
)

func TestCapabilitiesCoverValidatorKinds(t *testing.T) {
	caps := Capabilities()
	if caps.SchemaVersion != CurrentSchemaVersion {
		t.Errorf("Capabilities().SchemaVersion = %d, want %d", caps.SchemaVersion, CurrentSchemaVersion)
	}
	// Every layout the validator accepts has a descriptor, and every
	// descriptor names a layout the validator accepts.
	for _, kind := range []LayoutKind{LayoutChat, LayoutScene} {
		if _, ok := FindLayout(kind); !ok {
			t.Errorf("FindLayout(%q) = not found", string(kind))
		}
	}
	if _, ok := FindLayout("grid"); ok {
		t.Error("FindLayout(grid) = found, want not found")
	}
	for _, kind := range []ElementKind{ElementButton, ElementHotspot, ElementImage, ElementText} {
		desc, ok := FindComponent(kind)
		if !ok {
			t.Errorf("FindComponent(%q) = not found", string(kind))
			continue
		}
		if len(desc.Layouts) == 0 {
			t.Errorf("FindComponent(%q) has no layout rules", string(kind))
		}
	}
	if _, ok := FindComponent("video"); ok {
		t.Error("FindComponent(video) = found, want not found")
	}
	for _, kind := range []EffectKind{EffectSet, EffectNavigate, EffectNotify} {
		if _, ok := FindEffect(kind); !ok {
			t.Errorf("FindEffect(%q) = not found", string(kind))
		}
	}
	if _, ok := FindEffect("teleport"); ok {
		t.Error("FindEffect(teleport) = found, want not found")
	}
	// Hotspot supports scene only; every other component supports
	// both layouts.
	hotspot, _ := FindComponent(ElementHotspot)
	if _, ok := hotspot.RectRuleFor(LayoutChat); ok {
		t.Error("hotspot RectRuleFor(chat) = supported, want unsupported")
	}
	if rule, ok := hotspot.RectRuleFor(LayoutScene); !ok || rule != RectRequired {
		t.Errorf("hotspot RectRuleFor(scene) = %q, %v; want required, true", rule, ok)
	}
	button, _ := FindComponent(ElementButton)
	if rule, ok := button.RectRuleFor(LayoutChat); !ok || rule != RectProhibited {
		t.Errorf("button RectRuleFor(chat) = %q, %v; want prohibited, true", rule, ok)
	}
	if rule, ok := button.RectRuleFor(LayoutScene); !ok || rule != RectOptional {
		t.Errorf("button RectRuleFor(scene) = %q, %v; want optional, true", rule, ok)
	}
	// Display components never accept actionId; interactive ones do.
	for _, kind := range []ElementKind{ElementImage, ElementText} {
		desc, _ := FindComponent(kind)
		if contains(desc.RequiredFields, "actionId") || contains(desc.OptionalFields, "actionId") {
			t.Errorf("%s descriptor allows actionId", string(kind))
		}
		if desc.Interaction != "display" {
			t.Errorf("%s interaction = %q, want display", string(kind), desc.Interaction)
		}
	}
	for _, kind := range []ElementKind{ElementButton, ElementHotspot} {
		desc, _ := FindComponent(kind)
		if desc.Interaction != "action" {
			t.Errorf("%s interaction = %q, want action", string(kind), desc.Interaction)
		}
	}
	// Descriptors are JSON-marshalable for the capability endpoint
	// and the creator agent.
	if _, err := json.Marshal(caps); err != nil {
		t.Errorf("json.Marshal(Capabilities()): %v", err)
	}
}
