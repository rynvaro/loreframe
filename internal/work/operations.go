package work

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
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

// MarshalJSON emits the canonical form of an operation: "op", every
// field the operation requires (even when empty, so the strict decoder
// judges the value instead of reporting it missing) and any other field
// only when it is set, so a field the operation does not allow is
// rejected on decode instead of silently dropped. ApplyBatch relies on
// this lossless form to check and copy batches from Go callers.
func (op Operation) MarshalJSON() ([]byte, error) {
	allowed := opFields[op.Op]
	fields := []struct {
		name  string
		value any
		set   bool
	}{
		{"id", op.ID, op.ID != ""},
		{"pageId", op.PageID, op.PageID != ""},
		{"elementId", op.ElementID, op.ElementID != ""},
		{"title", op.Title, op.Title != ""},
		{"character", op.Character, op.Character != nil},
		{"opening", op.Opening, op.Opening != nil},
		{"page", op.Page, op.Page != nil},
		{"element", op.Element, op.Element != nil},
		{"action", op.Action, op.Action != nil},
		{"variable", op.Variable, op.Variable != nil},
		{"entry", op.Entry, op.Entry != nil},
		{"asset", op.Asset, op.Asset != nil},
	}
	name, err := json.Marshal(string(op.Op))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(`{"op":`)
	buf.Write(name)
	for _, f := range fields {
		if !f.set && !contains(allowed, f.name) {
			continue
		}
		value, err := json.Marshal(f.value)
		if err != nil {
			return nil, fmt.Errorf("operation field %q: %w", f.name, err)
		}
		fmt.Fprintf(&buf, ",%q:", f.name)
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func opPath(i int) string { return fmt.Sprintf("operations[%d]", i) }

// missingOperationField is created only for fields named by the work
// contract, never from a model- or author-supplied key.
type missingOperationField struct {
	op    OpName
	field string
}

func (e *missingOperationField) Error() string {
	if e.op == "" {
		return fmt.Sprintf("field %q is required", e.field)
	}
	return fmt.Sprintf("%s: field %q is required", e.op, e.field)
}

// DecodeOperations strictly decodes a JSON array of operations. It
// rejects oversized input, duplicate keys, unknown operations, and
// fields that are missing or not allowed for the operation. All
// operation problems are reported at once.
func DecodeOperations(data []byte) ([]Operation, error) {
	failCode := func(phase, code, path, msg string) error {
		return &ValidationError{Phase: phase, Details: []FieldError{{Path: path, Code: code, Message: msg}}}
	}
	fail := func(path, msg string) error { return failCode(PhaseOperation, CodeInvalidInput, path, msg) }
	malformed := func(msg string) error { return failCode(PhaseRequest, CodeMalformedRequest, "operations", msg) }
	if len(data) > MaxOperationBatchBytes {
		return nil, failCode(PhaseRequest, CodeRequestTooLarge, "operations", fmt.Sprintf("operation batch is %d bytes, over the %d byte limit", len(data), MaxOperationBatchBytes))
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, malformed("operations must be a JSON array")
	}
	if !json.Valid(trimmed) {
		return nil, malformed("malformed operations: invalid JSON")
	}
	if err := CheckDuplicateKeys(trimmed); err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			// Keep the specific path and code; re-root "$" at "operations".
			for i := range ve.Details {
				ve.Details[i].Path = "operations" + strings.TrimPrefix(ve.Details[i].Path, "$")
			}
			return nil, ve
		}
		return nil, malformed(err.Error())
	}
	var raws []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&raws); err != nil {
		return nil, malformed(fmt.Sprintf("malformed operations: %v", err))
	}
	// A second Decode must reach EOF: Decoder.More() accepts a
	// trailing closing delimiter, so it cannot prove the input held
	// exactly one JSON array. (json.Valid and CheckDuplicateKeys above
	// already reject trailing data; this keeps the decoder correct
	// on its own.)
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, malformed("unexpected trailing data")
		}
		return nil, malformed(fmt.Sprintf("malformed operations: %v", err))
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
			detail := FieldError{Path: opPath(i), Code: CodeInvalidInput, Message: err.Error()}
			var missing *missingOperationField
			if errors.As(err, &missing) {
				detail.Path += "." + missing.field
				detail.missingRequiredOperationField = true
			}
			details = append(details, detail)
			continue
		}
		details = append(details, targetIDErrors(i, &ops[i])...)
	}
	if len(details) > 0 {
		return nil, &ValidationError{Phase: PhaseOperation, Details: details}
	}
	return ops, nil
}

// targetIDErrors checks the identifier fields of one decoded operation
// at the operation boundary. Whether a target exists is checked when
// the operation is applied, and cross-references once on the final
// candidate. The message never echoes the untrusted value.
func targetIDErrors(i int, op *Operation) []FieldError {
	var out []FieldError
	check := func(field, id string) {
		if !ValidID(id) {
			out = append(out, FieldError{Path: opPath(i) + "." + field, Code: CodeInvalidInput,
				Message: fmt.Sprintf("%s is not a valid ID: use 1-%d ASCII letters, digits, '_' or '-', starting with a letter or digit", field, MaxIDLength)})
		}
	}
	allowed := opFields[op.Op]
	if contains(allowed, "id") {
		check("id", op.ID)
	}
	if contains(allowed, "pageId") {
		check("pageId", op.PageID)
	}
	if contains(allowed, "elementId") {
		check("elementId", op.ElementID)
	}
	if op.Element != nil {
		check("element.id", op.Element.ID)
	}
	return out
}

func decodeOperation(raw json.RawMessage, op *Operation) error {
	fields, err := strictObject(raw, "op", "id", "pageId", "elementId", "title",
		"character", "opening", "page", "element", "action", "variable", "entry", "asset")
	if err != nil {
		return err
	}
	if err := requireField(fields, "op"); err != nil {
		return &missingOperationField{field: "op"}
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
			return &missingOperationField{op: op.Op, field: name}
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
// initial creation and manual saves. ops are first checked and copied
// through the strict operation decoder, so direct Go callers get the
// same contract as request input and the candidate never shares
// storage with ops. Operations only check their local target
// (page/element existence); cross-resource references are checked once
// on the final candidate, so a batch may create and repair references
// together. base is never modified. On any error no candidate is
// returned.
func ApplyBatch(base *WorkDefinition, ops []Operation, catalog Catalog) (*WorkDefinition, error) {
	if base == nil {
		return nil, &ValidationError{Phase: PhaseCandidate, Details: []FieldError{{Path: "$", Code: CodeInvalidWork, Message: "base definition is required"}}}
	}
	owned, err := ownOperations(ops)
	if err != nil {
		return nil, err
	}
	cand, err := cloneDefinition(base)
	if err != nil {
		return nil, err
	}
	for i := range owned {
		if fe := applyOperation(cand, i, &owned[i]); fe != nil {
			return nil, &ValidationError{Phase: PhaseCandidate, Details: []FieldError{*fe}}
		}
	}
	if err := Validate(cand, catalog); err != nil {
		return nil, err
	}
	return cand, nil
}

// ownOperations enforces the operation contract for direct Go callers
// and returns an independent copy: the count is checked before
// encoding, then the batch goes through the same strict decoder as
// request input, so no slice, RawMessage or pointer is shared with ops.
func ownOperations(ops []Operation) ([]Operation, error) {
	invalid := func(msg string) error {
		return &ValidationError{Phase: PhaseOperation, Details: []FieldError{{Path: "operations", Code: CodeInvalidInput, Message: msg}}}
	}
	if len(ops) == 0 {
		return nil, invalid("operation batch must not be empty")
	}
	if len(ops) > MaxOperations {
		return nil, invalid(fmt.Sprintf("operation batch has %d operations, over the %d limit", len(ops), MaxOperations))
	}
	// Marshal also rejects values that have no JSON form, such as a
	// non-finite rect coordinate or an invalid raw JSON value.
	data, err := json.Marshal(ops)
	if err != nil {
		return nil, invalid(fmt.Sprintf("operations cannot be serialized: %v", err))
	}
	return DecodeOperations(data)
}

// cloneDefinition deep-copies a definition through its canonical
// JSON form so no slice, map or pointer is shared with the base.
func cloneDefinition(def *WorkDefinition) (*WorkDefinition, error) {
	data, err := json.Marshal(def)
	if err == nil {
		var cp *WorkDefinition
		if cp, err = Decode(data); err == nil {
			return cp, nil
		}
	}
	// The base is server-held content; failing to copy it is not a
	// problem with the request, so it is reported in PhaseCandidate.
	return nil, &ValidationError{Phase: PhaseCandidate, Details: []FieldError{{Path: "$", Code: CodeInvalidWork, Message: fmt.Sprintf("base definition cannot be copied: %v", err)}}}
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
