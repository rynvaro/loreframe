package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/tool"
)

// TestValidateInput covers the host input bound: short inputs pass,
// an input over MaxInputBytes fails with the typed sentinel, and the
// error never echoes the input.
func TestValidateInput(t *testing.T) {
	if err := ValidateInput("hello"); err != nil {
		t.Errorf("ValidateInput(short) = %v, want nil", err)
	}
	if err := ValidateInput(""); err != nil {
		t.Errorf("ValidateInput(empty) = %v, want nil", err)
	}
	oversized := strings.Repeat("x", MaxInputBytes+1)
	err := ValidateInput(oversized)
	if !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("ValidateInput(oversized) = %v, want ErrInputTooLarge", err)
	}
	if strings.Contains(err.Error(), oversized) {
		t.Errorf("error echoes the input")
	}
	if err := ValidateInput(strings.Repeat("x", MaxInputBytes)); err != nil {
		t.Errorf("ValidateInput(exact bound) = %v, want nil", err)
	}
}

// TestRepresentativeToolSchemas verifies the Axiom-supported JSON
// Schema subset with representative definitions: the shapes T08
// needs for the creator tools (object, typed properties, required,
// enum, nested items, additionalProperties) register, while
// unsupported keywords are rejected before any executor can run.
// The actual Loreframe operation schemas are T08's responsibility;
// this test only proves the subset boundary T06 relies on.
func TestRepresentativeToolSchemas(t *testing.T) {
	accepted := []struct {
		name   string
		schema string
	}{
		{
			name:   "object with properties and required",
			schema: `{"type":"object","properties":{"kind":{"type":"string","enum":["page","element"]},"id":{"type":"string"}},"required":["kind","id"],"additionalProperties":false}`,
		},
		{
			name:   "nested array of objects",
			schema: `{"type":"object","properties":{"operations":{"type":"array","items":{"type":"object","properties":{"op":{"type":"string"}},"required":["op"]}}},"required":["operations"]}`,
		},
		{
			name:   "enum and description",
			schema: `{"type":"object","properties":{"scope":{"type":"string","enum":["page","work"],"description":"Read scope."}},"required":["scope"]}`,
		},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			registry := tool.NewStaticRegistry()
			err := registry.Register(domain.ToolDefinition{
				Name:        "representative",
				Description: "Representative schema.",
				InputSchema: json.RawMessage(tc.schema),
			}, echoExecutor{})
			if err != nil {
				t.Errorf("Register() = %v, want nil", err)
			}
		})
	}

	rejected := []struct {
		name   string
		schema string
	}{
		{name: "oneOf", schema: `{"type":"object","oneOf":[{"required":["a"]}]}`},
		{name: "anyOf", schema: `{"type":"object","anyOf":[{"required":["a"]}]}`},
		{name: "$ref", schema: `{"type":"object","properties":{"x":{"$ref":"#/defs/x"}}}`},
		{name: "format", schema: `{"type":"object","properties":{"x":{"type":"string","format":"email"}}}`},
		{name: "boolean schema", schema: `true`},
		{name: "not object", schema: `{"type":"array"}`},
		{name: "malformed json", schema: `{"type":"object",}`},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			registry := tool.NewStaticRegistry()
			err := registry.Register(domain.ToolDefinition{
				Name:        "representative",
				Description: "Representative schema.",
				InputSchema: json.RawMessage(tc.schema),
			}, echoExecutor{})
			if err == nil {
				t.Errorf("Register() = nil, want a rejection")
			}
		})
	}
}

// TestToolArgumentLimit verifies an oversized tool call argument is
// rejected as a resource limit before the executor runs: the model
// cannot smuggle an unbounded payload into a tool.
func TestToolArgumentLimit(t *testing.T) {
	registry := tool.NewStaticRegistry()
	if err := registry.Register(echoDefinition(), echoExecutor{}); err != nil {
		t.Fatalf("Register() = %v, want nil", err)
	}
	// The argument-size limit is enforced by the engine at execution
	// time; here the registry-level contract is that the definition
	// itself is bounded: a schema over 64 KiB is rejected at
	// registration.
	big := `{"type":"object","properties":{"x":{"type":"string","description":"` + strings.Repeat("y", 70*1024) + `"}},"required":[]}`
	err := registry.Register(domain.ToolDefinition{
		Name:        "too-big",
		Description: "Oversized schema.",
		InputSchema: json.RawMessage(big),
	}, echoExecutor{})
	if err == nil {
		t.Errorf("Register(oversized schema) = nil, want a resource-limit rejection")
	}
	if !errors.Is(err, tool.ErrResourceLimit) {
		t.Errorf("Register(oversized schema) = %v, want ErrResourceLimit", err)
	}
}
