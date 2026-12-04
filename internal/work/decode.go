package work

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Decode strictly decodes one WorkDefinition document: it rejects
// documents over MaxWorkBytes, duplicate JSON object keys at any
// depth, unknown fields, malformed JSON and trailing data. It performs
// no semantic validation; use Validate for that, or DecodeAndValidate
// for both steps.
func Decode(data []byte) (*WorkDefinition, error) {
	if len(data) > MaxWorkBytes {
		return nil, &ValidationError{Details: []FieldError{{
			Path:    "$",
			Code:    CodeInvalidInput,
			Message: fmt.Sprintf("work definition is %d bytes, over the %d byte limit", len(data), MaxWorkBytes),
		}}}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ValidationError{Details: []FieldError{{
			Path:    "$",
			Code:    CodeInvalidInput,
			Message: "work definition must be a JSON object",
		}}}
	}
	if err := CheckDuplicateKeys(data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var def WorkDefinition
	if err := dec.Decode(&def); err != nil {
		return nil, &ValidationError{Details: []FieldError{{
			Path:    "$",
			Code:    CodeInvalidInput,
			Message: fmt.Sprintf("malformed work definition: %v", err),
		}}}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, &ValidationError{Details: []FieldError{{
				Path:    "$",
				Code:    CodeInvalidInput,
				Message: "trailing data after the work definition object",
			}}}
		}
		return nil, &ValidationError{Details: []FieldError{{
			Path:    "$",
			Code:    CodeInvalidInput,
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
		return &ValidationError{Details: []FieldError{{
			Path:    path,
			Code:    CodeInvalidInput,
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
				return &ValidationError{Details: []FieldError{{
					Path:    path,
					Code:    CodeInvalidInput,
					Message: fmt.Sprintf("malformed JSON: %v", err),
				}}}
			}
			key, ok := keyTok.(string)
			if !ok {
				return &ValidationError{Details: []FieldError{{
					Path:    path,
					Code:    CodeInvalidInput,
					Message: "malformed JSON: object key is not a string",
				}}}
			}
			if seen[key] {
				return &ValidationError{Details: []FieldError{{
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
			return &ValidationError{Details: []FieldError{{
				Path:    path,
				Code:    CodeInvalidInput,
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
			return &ValidationError{Details: []FieldError{{
				Path:    path,
				Code:    CodeInvalidInput,
				Message: fmt.Sprintf("malformed JSON: %v", err),
			}}}
		}
		return nil
	default:
		return nil
	}
}
