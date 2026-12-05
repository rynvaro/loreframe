package work

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// Decode strictly decodes one WorkDefinition document: it rejects
// documents over MaxWorkBytes, duplicate JSON object keys at any
// depth, unknown fields (including case variants of known fields),
// null values, malformed JSON and trailing data. Kind-specific field
// compatibility is enforced by the per-type UnmarshalJSON methods in
// strict.go. Decode performs no semantic validation; use Validate
// for that, or DecodeAndValidate for both steps.
func Decode(data []byte) (*WorkDefinition, error) {
	if len(data) > MaxWorkBytes {
		return nil, &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
			Path:    "$",
			Code:    CodeRequestTooLarge,
			Message: fmt.Sprintf("work definition is %d bytes, over the %d byte limit", len(data), MaxWorkBytes),
		}}}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
			Path:    "$",
			Code:    CodeMalformedRequest,
			Message: "work definition must be a JSON object",
		}}}
	}
	if err := CheckDuplicateKeys(data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var def WorkDefinition
	if err := dec.Decode(&def); err != nil {
		return nil, &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
			Path:    "$",
			Code:    CodeMalformedRequest,
			Message: fmt.Sprintf("malformed work definition: %v", err),
		}}}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
				Path:    "$",
				Code:    CodeMalformedRequest,
				Message: "trailing data after the work definition object",
			}}}
		}
		return nil, &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
			Path:    "$",
			Code:    CodeMalformedRequest,
			Message: fmt.Sprintf("malformed work definition: %v", err),
		}}}
	}
	return &def, nil
}

// DecodeAndValidate strictly decodes and then semantically validates
// a WorkDefinition document. Pass a Catalog to also verify approved
// asset identity and scene geometry against the catalog; pass nil to
// skip catalog-dependent checks.
func DecodeAndValidate(data []byte, catalog Catalog) (*WorkDefinition, error) {
	def, err := Decode(data)
	if err != nil {
		return nil, err
	}
	if err := Validate(def, catalog); err != nil {
		return nil, err
	}
	return def, nil
}

// strictObject decodes data as one JSON object and returns its raw
// fields. It is the shared helper for the per-type UnmarshalJSON
// methods in strict.go. Keys must match allowed exactly
// (case-sensitive): unknown keys, including case variants of known
// fields such as "CharacterID", are rejected. A present field must
// carry a non-null value; absence is expressed by omitting the key.
// Duplicate keys are rejected earlier by CheckDuplicateKeys, which
// runs over the whole document before any UnmarshalJSON.
//
// Note for T03: strictObject uses map unmarshaling and cannot detect
// duplicate keys on its own, so any complete operation batch must go
// through CheckDuplicateKeys over the whole document before per-type
// UnmarshalJSON is called on it. Decode does this; direct callers of
// the per-type UnmarshalJSON methods must do the same.
func strictObject(data []byte, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("value must be a JSON object")
	}
	known := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		known[name] = true
	}
	// Check field names in sorted order so the first reported error
	// is deterministic; map iteration order is not.
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := fields[name]
		if !known[name] {
			return nil, fmt.Errorf("unknown field %q", name)
		}
		if isJSONNull(raw) {
			return nil, fmt.Errorf("field %q must not be null", name)
		}
	}
	return fields, nil
}

// isJSONNull reports whether raw is the JSON literal null.
func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// decodeField unmarshals one named field into target and reports
// whether the field was present. The caller owns required-field and
// kind-specific checks.
func decodeField(fields map[string]json.RawMessage, name string, target any) (bool, error) {
	raw, ok := fields[name]
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return true, err
	}
	return true, nil
}

// requireField reports an error when a named field is absent. Use it
// where a zero value is indistinguishable from absence and the
// missing field matters at decode time: complete rect coordinates,
// required collection fields (an empty authored collection is {}
// or [], never null or absent), and WorldbookEntry.enabled, where a
// missing key must not be equivalent to an authored false. Other
// required fields are reported by Validate.
func requireField(fields map[string]json.RawMessage, name string) error {
	if _, ok := fields[name]; !ok {
		return fmt.Errorf("field %q is required", name)
	}
	return nil
}

// CheckDuplicateKeys rejects duplicate object keys anywhere in a JSON
// document. encoding/json silently keeps the last value, so duplicate
// keys must be caught with a token stream before decoding. It is
// exported so the asset catalog can apply the same strictness.
func CheckDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	// UseNumber keeps out-of-range numbers as literals so the token
	// walk does not fail before semantic validation can report them.
	dec.UseNumber()
	if err := checkDuplicateKeysValue(dec, "$"); err != nil {
		return err
	}
	return nil
}

// checkDuplicateKeysValue walks one JSON value from the token stream,
// tracking object keys per nesting level.
func checkDuplicateKeysValue(dec *json.Decoder, path string) error {
	tok, err := dec.Token()
	if err != nil {
		return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
			Path:    path,
			Code:    CodeMalformedRequest,
			Message: fmt.Sprintf("malformed JSON: %v", err),
		}}}
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
					Path:    path,
					Code:    CodeMalformedRequest,
					Message: fmt.Sprintf("malformed JSON: %v", err),
				}}}
			}
			key, ok := keyTok.(string)
			if !ok {
				return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
					Path:    path,
					Code:    CodeMalformedRequest,
					Message: "malformed JSON: object key is not a string",
				}}}
			}
			if seen[key] {
				return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
					Path:    path + "." + key,
					Code:    CodeDuplicateKey,
					Message: fmt.Sprintf("duplicate key %q", key),
				}}}
			}
			seen[key] = true
			if err := checkDuplicateKeysValue(dec, path+"."+key); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
				Path:    path,
				Code:    CodeMalformedRequest,
				Message: fmt.Sprintf("malformed JSON: %v", err),
			}}}
		}
		return nil
	case '[':
		for i := 0; dec.More(); i++ {
			if err := checkDuplicateKeysValue(dec, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return &ValidationError{Phase: PhaseRequest, Details: []FieldError{{
				Path:    path,
				Code:    CodeMalformedRequest,
				Message: fmt.Sprintf("malformed JSON: %v", err),
			}}}
		}
		return nil
	default:
		return nil
	}
}
