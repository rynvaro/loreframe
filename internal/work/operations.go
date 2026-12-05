package work

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// OpName identifies one typed domain operation (D5 section 4).
type OpName string

// Supported operations. There is no generic delete and no patch.
const (
	OpSetTitle             OpName = "set_title"
	OpUpsertCharacter      OpName = "upsert_character"
	OpSetOpening           OpName = "set_opening"
	OpSetEntryPage         OpName = "set_entry_page"
	OpUpsertVariable       OpName = "upsert_variable"
	OpUpsertPage           OpName = "upsert_page"
	OpUpsertElement        OpName = "upsert_element"
	OpRemoveElement        OpName = "remove_element"
	OpUpsertAction         OpName = "upsert_action"
	OpUpsertWorldbookEntry OpName = "upsert_worldbook_entry"
	OpUpsertAsset          OpName = "upsert_asset"
)

// MaxOperations bounds the number of operations in one batch. The
// value is the initial "Operations per batch" limit in D7 section 9.
const MaxOperations = 64

// MaxOperationBatchBytes bounds the encoded operations array. It stays
// below the 1 MiB JSON request body limit in D7 section 9, leaving
// 4 KiB for the enclosing request fields (requestId, baseRevisionId).
// The resulting candidate is separately bounded by MaxWorkBytes.
const MaxOperationBatchBytes = 1<<20 - 4<<10

// opFields lists, per operation, the exact set of fields besides
// "op" that must be present. Any other field is rejected.
var opFields = map[OpName][]string{
	OpSetTitle:             {"title"},
	OpUpsertCharacter:      {"id", "character"},
	OpSetOpening:           {"opening"},
	OpSetEntryPage:         {"pageId"},
	OpUpsertVariable:       {"id", "variable"},
	OpUpsertPage:           {"id", "page"},
	OpUpsertElement:        {"pageId", "element"},
	OpRemoveElement:        {"pageId", "elementId"},
	OpUpsertAction:         {"id", "action"},
	OpUpsertWorldbookEntry: {"id", "entry"},
	OpUpsertAsset:          {"id", "asset"},
}

// PageHeader is the upsert_page payload: page title and layout only.
// upsert_page never carries elements; existing elements are kept and
// a new page starts with an empty element list.
type PageHeader struct {
	Title  string `json:"title"`
	Layout Layout `json:"layout"`
}

func (h *PageHeader) UnmarshalJSON(data []byte) error {
	fields, err := strictObject(data, "title", "layout")
	if err != nil {
		return err
	}
	if _, err := decodeField(fields, "title", &h.Title); err != nil {
		return err
	}
	if _, err := decodeField(fields, "layout", &h.Layout); err != nil {
		return err
	}
	return nil
}

// Operation is one strictly decoded domain operation. Map-keyed
// resources carry their ID in ID because mapped values do not
// duplicate it; elements carry their own id.
type Operation struct {
	Op        OpName          `json:"op"`
	ID        string          `json:"id,omitempty"`
	PageID    string          `json:"pageId,omitempty"`
	ElementID string          `json:"elementId,omitempty"`
	Title     string          `json:"title,omitempty"`
	Character *Character      `json:"character,omitempty"`
	Opening   *Opening        `json:"opening,omitempty"`
	Page      *PageHeader     `json:"page,omitempty"`
	Element   *Element        `json:"element,omitempty"`
	Action    *Action         `json:"action,omitempty"`
	Variable  *Variable       `json:"variable,omitempty"`
	Entry     *WorldbookEntry `json:"entry,omitempty"`
	Asset     *AssetRef       `json:"asset,omitempty"`
}

func opPath(i int) string { return fmt.Sprintf("operations[%d]", i) }

// DecodeOperations strictly decodes a JSON array of operations. It
// rejects oversized input, duplicate keys, unknown operations, and
// fields that are missing or not allowed for the operation. All
// operation problems are reported at once.
func DecodeOperations(data []byte) ([]Operation, error) {
	failCode := func(code, path, msg string) error {
		return &ValidationError{Details: []FieldError{{Path: path, Code: code, Message: msg}}}
	}
	fail := func(path, msg string) error { return failCode(CodeInvalidInput, path, msg) }
	malformed := func(msg string) error { return failCode(CodeMalformedRequest, "operations", msg) }
	if len(data) > MaxOperationBatchBytes {
		return nil, failCode(CodeRequestTooLarge, "operations", fmt.Sprintf("operation batch is %d bytes, over the %d byte limit", len(data), MaxOperationBatchBytes))
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, malformed("operations must be a JSON array")
	}
	if !json.Valid(trimmed) {
		return nil, malformed("malformed operations: invalid JSON")
	}
	if err := CheckDuplicateKeys(trimmed); err != nil {
		return nil, &ValidationError{Details: []FieldError{{Path: "operations", Code: CodeDuplicateKey, Message: err.Error()}}}
	}
	var raws []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&raws); err != nil {
		return nil, malformed(fmt.Sprintf("malformed operations: %v", err))
	}
	if dec.More() {
		return nil, malformed("unexpected trailing data")
	}
	if len(raws) == 0 {
		return nil, fail("operations", "operation batch must not be empty")
	}
	if len(raws) > MaxOperations {
		return nil, fail("operations", fmt.Sprintf("operation batch has %d operations, over the %d limit", len(raws), MaxOperations))
	}
	ops := make([]Operation, len(raws))
	var details []FieldError
	for i, raw := range raws {
		if err := decodeOperation(raw, &ops[i]); err != nil {
			details = append(details, FieldError{Path: opPath(i), Code: CodeInvalidInput, Message: err.Error()})
		}
	}
	if len(details) > 0 {
		return nil, &ValidationError{Details: details}
	}
	return ops, nil
}

func decodeOperation(raw json.RawMessage, op *Operation) error {
	fields, err := strictObject(raw, "op", "id", "pageId", "elementId", "title",
		"character", "opening", "page", "element", "action", "variable", "entry", "asset")
	if err != nil {
		return err
	}
	if err := requireField(fields, "op"); err != nil {
		return err
	}
	if _, err := decodeField(fields, "op", &op.Op); err != nil {
		return err
	}
	allowed, ok := opFields[op.Op]
	if !ok {
		return fmt.Errorf("unknown operation %q", string(op.Op))
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name != "op" && !contains(allowed, name) {
			return fmt.Errorf("field %q is not allowed for %s", name, string(op.Op))
		}
	}
	for _, name := range allowed {
		if err := requireField(fields, name); err != nil {
			return fmt.Errorf("%s: %w", string(op.Op), err)
		}
	}
	targets := map[string]any{
		"id": &op.ID, "pageId": &op.PageID, "elementId": &op.ElementID, "title": &op.Title,
		"character": &op.Character, "opening": &op.Opening, "page": &op.Page,
		"element": &op.Element, "action": &op.Action, "variable": &op.Variable,
		"entry": &op.Entry, "asset": &op.Asset,
	}
	for _, name := range allowed {
		if _, err := decodeField(fields, name, targets[name]); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	return nil
}

// ApplyBatch applies ops in order to an independent copy of base and
// validates the final candidate with the same Validate used for
// initial creation and manual saves. Operations only check their
// local target (page/element existence); cross-resource references
// are checked once on the final candidate, so a batch may create and
// repair references together. base is never modified. On any error
// no candidate is returned.
func ApplyBatch(base *WorkDefinition, ops []Operation, catalog Catalog) (*WorkDefinition, error) {
	if base == nil {
		return nil, &ValidationError{Details: []FieldError{{Path: "$", Code: CodeInvalidWork, Message: "base definition is required"}}}
	}
	cand, err := cloneDefinition(base)
	if err != nil {
		return nil, err
	}
	for i := range ops {
		if fe := applyOperation(cand, i, &ops[i]); fe != nil {
			return nil, &ValidationError{Details: []FieldError{*fe}}
		}
	}
	if err := Validate(cand, catalog); err != nil {
		return nil, err
	}
	return cand, nil
}

// cloneDefinition deep-copies a definition through its canonical
// JSON form so no slice, map or pointer is shared with the base.
func cloneDefinition(def *WorkDefinition) (*WorkDefinition, error) {
	data, err := json.Marshal(def)
	if err != nil {
		return nil, &ValidationError{Details: []FieldError{{Path: "$", Code: CodeInvalidWork, Message: fmt.Sprintf("base definition cannot be serialized: %v", err)}}}
	}
	return Decode(data)
}

func applyOperation(c *WorkDefinition, i int, op *Operation) *FieldError {
	ref := func(field, format string, args ...any) *FieldError {
		return &FieldError{Path: opPath(i) + "." + field, Code: CodeInvalidReference, Message: fmt.Sprintf(format, args...)}
	}
	switch op.Op {
	case OpSetTitle:
		c.Title = op.Title
	case OpUpsertCharacter:
		c.Characters[op.ID] = *op.Character
	case OpSetOpening:
		c.Opening = *op.Opening
	case OpSetEntryPage:
		c.EntryPageID = op.PageID
	case OpUpsertVariable:
		c.Variables[op.ID] = *op.Variable
	case OpUpsertPage:
		elements := []Element{}
		if existing, ok := c.Pages[op.ID]; ok {
			elements = existing.Elements
		}
		c.Pages[op.ID] = Page{Title: op.Page.Title, Layout: op.Page.Layout, Elements: elements}
	case OpUpsertElement:
		page, ok := c.Pages[op.PageID]
		if !ok {
			return ref("pageId", "page %q does not exist", op.PageID)
		}
		if idx := elementIndex(page.Elements, op.Element.ID); idx >= 0 {
			page.Elements[idx] = *op.Element
		} else {
			page.Elements = append(page.Elements, *op.Element)
		}
		c.Pages[op.PageID] = page
	case OpRemoveElement:
		page, ok := c.Pages[op.PageID]
		if !ok {
			return ref("pageId", "page %q does not exist", op.PageID)
		}
		idx := elementIndex(page.Elements, op.ElementID)
		if idx < 0 {
			return ref("elementId", "element %q does not exist on page %q", op.ElementID, op.PageID)
		}
		page.Elements = append(page.Elements[:idx:idx], page.Elements[idx+1:]...)
		c.Pages[op.PageID] = page
	case OpUpsertAction:
		c.Actions[op.ID] = *op.Action
	case OpUpsertWorldbookEntry:
		c.Worldbook[op.ID] = *op.Entry
	case OpUpsertAsset:
		c.Assets[op.ID] = *op.Asset
	default:
		return &FieldError{Path: opPath(i) + ".op", Code: CodeInvalidInput, Message: fmt.Sprintf("unknown operation %q", string(op.Op))}
	}
	return nil
}

func elementIndex(elements []Element, id string) int {
	for i := range elements {
		if elements[i].ID == id {
			return i
		}
	}
	return -1
}
