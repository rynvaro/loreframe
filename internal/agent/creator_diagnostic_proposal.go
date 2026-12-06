package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/rynvaro/loreframe/internal/work"
)

const maxDiagnosticOperationKinds = 8
const maxDiagnosticValidationDetails = 3

// Observations are captured at the executor boundary, only when diagnostics
// are enabled. They hold schema vocabulary and counts, never raw input.
type creatorProposalDiagnostic struct {
	callID     string
	count      int
	countKnown bool
	truncated  bool
	kinds      []string
	issues     []creatorValidationDiagnostic
}

type creatorValidationDiagnostic struct {
	code, field, reason string
	operation           int // -1 unless the validator supplies an operation path
}

type creatorProposalDiagnostics struct {
	mu    sync.Mutex
	notes []creatorProposalDiagnostic
}

func (d *creatorProposalDiagnostics) record(note creatorProposalDiagnostic) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.notes) < CreatorMaxSteps {
		d.notes = append(d.notes, note)
	}
}

func (d *creatorProposalDiagnostics) snapshot() []creatorProposalDiagnostic {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]creatorProposalDiagnostic(nil), d.notes...)
}

func (d *creatorProposalDiagnostic) decoded(ops []work.Operation) {
	d.count, d.countKnown = len(ops), true
	for _, op := range ops {
		d.addKind(string(op.Op))
	}
}

// Classify the shape of a rejected operation array without storing values.
// Stop at the authoritative operation-count limit; larger or syntactically
// ambiguous arrays do not report an exact count.
func (d *creatorProposalDiagnostic) classifyInput(raw json.RawMessage) {
	if len(raw) == 0 || len(raw) > work.MaxOperationBatchBytes || !json.Valid(raw) {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if first, err := dec.Token(); err != nil || first != json.Delim('[') {
		return
	}
	for dec.More() {
		if d.count == work.MaxOperations {
			d.truncated = true
			return
		}
		var item json.RawMessage
		if dec.Decode(&item) != nil {
			return
		}
		d.count++
		if len(d.kinds) == maxDiagnosticOperationKinds {
			d.truncated = true
			continue
		}
		var fields map[string]json.RawMessage
		var kind string
		if work.CheckDuplicateKeys(item) == nil && json.Unmarshal(item, &fields) == nil {
			if err := json.Unmarshal(fields["op"], &kind); err != nil {
				kind = ""
			}
		}
		d.addKind(kind)
	}
	d.countKnown = true
}

func (d *creatorProposalDiagnostic) addKind(value string) {
	if len(d.kinds) >= maxDiagnosticOperationKinds {
		d.truncated = true
		return
	}
	switch work.OpName(value) {
	case work.OpSetTitle, work.OpUpsertCharacter, work.OpSetOpening, work.OpSetEntryPage, work.OpUpsertVariable,
		work.OpUpsertPage, work.OpUpsertElement, work.OpRemoveElement, work.OpUpsertAction, work.OpUpsertWorldbookEntry, work.OpUpsertAsset:
		d.kinds = append(d.kinds, value)
	default:
		d.kinds = append(d.kinds, "unknown")
	}
}

var (
	creatorWorldbookPath = regexp.MustCompile(`^worldbook\.[^.]+\.(keywords|content)$`)
	creatorOperationPath = regexp.MustCompile(`^operations\[([0-9]{1,2})\](?:\.([a-zA-Z][a-zA-Z.]*))?$`)
	creatorLayoutPath    = regexp.MustCompile(`^pages\.[^.]+\.layout(?:\.(characterId|backgroundAssetId|aspectRatio|kind))?$`)
	creatorElementPath   = regexp.MustCompile(`^pages\.[^.]+\.elements(?:\[[0-9]+\])?(?:\.(actionId|assetId|id|kind|label|rect|text))?(?:\.[a-zA-Z]+)?$`)
	creatorEffectPath    = regexp.MustCompile(`^actions\.[^.]+\.effects(?:\[[0-9]+\])?(?:\.(kind|pageId|text|variable|value))?$`)
)

func (d *creatorProposalDiagnostic) rejected(err error) {
	var validation *work.ValidationError
	if !errors.As(err, &validation) {
		return
	}
	for _, detail := range validation.Details[:min(len(validation.Details), maxDiagnosticValidationDetails)] {
		d.issues = append(d.issues, classifyCreatorValidation(detail))
	}
}

func classifyCreatorValidation(detail work.FieldError) creatorValidationDiagnostic {
	row := creatorValidationDiagnostic{"unknown", "other", "", -1}
	switch detail.Code {
	case work.CodeRequestTooLarge, work.CodeMalformedRequest, work.CodeCandidateTooLarge, work.CodeDiffTooLarge,
		work.CodeInvalidInput, work.CodeInvalidWork, work.CodeInvalidReference, work.CodeInvalidElement,
		work.CodeInvalidGeometry, work.CodeInvalidType, work.CodeDuplicateKey, work.CodeUnsupportedSchema, work.CodeInvalidAsset:
		row.code = detail.Code
	}
	path := detail.Path
	switch {
	case path == "operations":
		row.field = "operations"
	case path == "entryPageId":
		row.field = "entry_page"
	case path == "opening.characterId":
		row.field = "opening_character"
	case creatorOperationPath.MatchString(path):
		match := creatorOperationPath.FindStringSubmatch(path)
		row.operation, _ = strconv.Atoi(match[1])
		row.field = "operation"
		field := knownOperationField(strings.Split(match[2], ".")[0])
		if field == "none" {
			field = safeOperationHint(detail).field
		}
		if field != "" && field != "none" {
			row.field = field
		}
	case row.code == work.CodeInvalidInput && creatorWorldbookPath.MatchString(path):
		// Empty and oversized values share the same path and validation code.
		// Match only fixed validator messages; emit neither the path nor message.
		switch creatorWorldbookPath.FindStringSubmatch(path)[1] {
		case "keywords":
			row.field = "worldbook_keywords"
			if detail.Message == "keywords must be a nonempty list" {
				row.reason = "empty_list"
			}
		case "content":
			row.field = "worldbook_content"
			if detail.Message == "content must not be empty" {
				row.reason = "empty"
			}
		}
	case creatorLayoutPath.MatchString(path):
		row.field = "page_layout"
		switch creatorLayoutPath.FindStringSubmatch(path)[1] {
		case "characterId":
			row.field = "chat_character"
			if row.code == work.CodeInvalidElement && strings.HasPrefix(detail.Message, "chat character ") &&
				strings.Contains(detail.Message, " does not match the opening character ") {
				row.reason = "opening_character_mismatch"
			}
		case "backgroundAssetId":
			row.field = "scene_background"
		case "aspectRatio":
			row.field = "scene_ratio"
		}
	case creatorElementPath.MatchString(path):
		row.field = "page_element"
		if creatorElementPath.FindStringSubmatch(path)[1] == "actionId" {
			row.field = "element_action"
		}
	case creatorEffectPath.MatchString(path):
		row.field = "action_effect"
		if creatorEffectPath.FindStringSubmatch(path)[1] == "pageId" {
			row.field = "navigate_page"
		}
	}
	return row
}

func (d creatorProposalDiagnostic) format(b *strings.Builder) {
	if d.countKnown {
		fmt.Fprintf(b, ":ops=%d", d.count)
	} else {
		b.WriteString(":ops=unknown")
	}
	if len(d.kinds) != 0 {
		b.WriteString("." + strings.Join(d.kinds, "+"))
	}
	if d.truncated {
		b.WriteString(".truncated")
	}
	for _, v := range d.issues {
		b.WriteString(":validation=")
		if v.operation >= 0 {
			fmt.Fprintf(b, "op%d.", v.operation)
		}
		b.WriteString(v.code + "." + v.field)
		if v.reason != "" {
			b.WriteString("." + v.reason)
		}
	}
}
