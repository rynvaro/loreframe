package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// strictFields decodes data as one JSON object and returns its raw
// fields. It is the shared helper for the request DTOs'
// UnmarshalJSON methods, following the work package's strictObject
// pattern: keys must match allowed exactly (case-sensitive), so
// unknown keys — including case variants of known fields such as
// "RequestId" — are rejected, and a present field must carry a
// non-null value. Absence is expressed by omitting the key; the
// returned map reports presence, so validators can reject
// present-but-empty cross-kind fields instead of treating them as
// absent. Duplicate keys are rejected earlier by CheckDuplicateKeys,
// which runs over the whole body before any UnmarshalJSON.
func strictFields(data []byte, allowed ...string) (map[string]json.RawMessage, error) {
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
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, fmt.Errorf("field %q must not be null", name)
		}
	}
	return fields, nil
}

// decodeStrictField unmarshals one named field into target and
// reports whether the field was present. The caller owns
// required-field and kind-specific checks.
func decodeStrictField(fields map[string]json.RawMessage, name string, target any) (bool, error) {
	raw, ok := fields[name]
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return true, err
	}
	return true, nil
}
