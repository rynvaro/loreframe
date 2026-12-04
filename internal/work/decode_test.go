package work

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadFixture reads a JSON fixture from testdata/.
func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// loadQuietBookshop reads the canonical fixture from the repository
// testdata directory.
func loadQuietBookshop(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatalf("read quiet bookshop fixture: %v", err)
	}
	return data
}

// errorCodes collects the codes of a ValidationError, or nil.
func errorCodes(err error) []string {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	codes := make([]string, 0, len(ve.Details))
	for _, d := range ve.Details {
		codes = append(codes, d.Code)
	}
	return codes
}

// hasCode reports whether any detail carries the code.
func hasCode(err error, code string) bool {
	for _, c := range errorCodes(err) {
		if c == code {
			return true
		}
	}
	return false
}

// hasPathCode reports whether any detail matches path and code.
func hasPathCode(err error, path, code string) bool {
	var ve *ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	for _, d := range ve.Details {
		if d.Path == path && d.Code == code {
			return true
		}
	}
	return false
}

func TestDecodeValidFixtures(t *testing.T) {
	for _, name := range []string{"valid-full.json"} {
		data := loadFixture(t, name)
		def, err := Decode(data)
		if err != nil {
			t.Fatalf("Decode(%s): %v", name, err)
		}
		if def.Title != "Fixture Full" {
			t.Errorf("Decode(%s): title = %q, want %q", name, def.Title, "Fixture Full")
		}
	}
	def, err := Decode(loadQuietBookshop(t))
	if err != nil {
		t.Fatalf("Decode(quiet bookshop): %v", err)
	}
	if def.Title != "The Quiet Bookshop" {
		t.Errorf("Decode(quiet bookshop): title = %q, want %q", def.Title, "The Quiet Bookshop")
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"whitespace", "  \n "},
		{"null", "null"},
		{"array", "[]"},
		{"number", "42"},
		{"string", `"work"`},
		{"malformed", `{"schemaVersion": 1,`},
		{"bad field type", `{"schemaVersion": "1"}`},
		{"schema float", `{"schemaVersion": 1.5}`},
	}
	for _, tc := range cases {
		_, err := Decode([]byte(tc.data))
		if err == nil {
			t.Errorf("Decode(%s) = nil error, want error", tc.name)
		}
	}
	for _, name := range []string{"duplicate-key.json", "trailing-data.json", "unknown-field.json"} {
		if _, err := Decode(loadFixture(t, name)); err == nil {
			t.Errorf("Decode(%s) = nil error, want error", name)
		}
	}
	// Duplicate keys nested inside an object, not only at the top.
	nested := `{"schemaVersion": 1, "pages": {"chat": {"title": "A", "title": "B"}}}`
	if _, err := Decode([]byte(nested)); !hasCode(err, CodeDuplicateKey) {
		t.Errorf("Decode(nested duplicate key): codes = %v, want %s", errorCodes(err), CodeDuplicateKey)
	}
}

func TestDecodeSizeLimit(t *testing.T) {
	data := loadFixture(t, "valid-full.json")
	// Pad with trailing whitespace to exceed the limit without
	// changing the document.
	padded := make([]byte, 0, MaxWorkBytes+16)
	padded = append(padded, data...)
	for len(padded) <= MaxWorkBytes {
		padded = append(padded, ' ')
	}
	if _, err := Decode(padded); err == nil {
		t.Error("Decode(oversized) = nil error, want error")
	}
	// Exactly at the limit still decodes (the fixture is far below
	// it, so pad to exactly the limit).
	exact := make([]byte, 0, MaxWorkBytes)
	exact = append(exact, data...)
	for len(exact) < MaxWorkBytes {
		exact = append(exact, ' ')
	}
	if _, err := Decode(exact); err != nil {
		t.Errorf("Decode(exactly at limit): %v", err)
	}
}

func TestTypedValue(t *testing.T) {
	cases := []struct {
		raw     string
		typ     VarType
		want    any
		wantErr bool
	}{
		{`true`, VarBoolean, true, false},
		{`false`, VarBoolean, false, false},
		{`"true"`, VarBoolean, nil, true},
		{`1`, VarBoolean, nil, true},
		{`null`, VarBoolean, nil, true},
		{`0`, VarInteger, int64(0), false},
		{`-42`, VarInteger, int64(-42), false},
		{`1e2`, VarInteger, int64(100), false},
		{`1.5`, VarInteger, nil, true},
		{`9007199254740991`, VarInteger, int64(9007199254740991), false},
		{`9007199254740993`, VarInteger, nil, true},
		{`-9007199254740992`, VarInteger, nil, true},
		{`1e999`, VarInteger, nil, true},
		{`null`, VarInteger, nil, true},
		{`0.5`, VarNumber, 0.5, false},
		{`-3`, VarNumber, float64(-3), false},
		{`1e999`, VarNumber, nil, true},
		{`"0.5"`, VarNumber, nil, true},
		{`"hello"`, VarString, "hello", false},
		{`""`, VarString, "", false},
		{`42`, VarString, nil, true},
		{`null`, VarString, nil, true},
		{`true`, VarType("date"), nil, true},
	}
	for _, tc := range cases {
		got, err := TypedValue([]byte(tc.raw), tc.typ)
		if tc.wantErr {
			if err == nil {
				t.Errorf("TypedValue(%s, %s) = %v, want error", tc.raw, tc.typ, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("TypedValue(%s, %s): %v", tc.raw, tc.typ, err)
			continue
		}
		if got != tc.want {
			t.Errorf("TypedValue(%s, %s) = %#v, want %#v", tc.raw, tc.typ, got, tc.want)
		}
	}
}

func TestDefaultValues(t *testing.T) {
	def, err := Decode(loadFixture(t, "valid-full.json"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	values, err := def.DefaultValues()
	if err != nil {
		t.Fatalf("DefaultValues: %v", err)
	}
	want := map[string]any{
		"metKeeper": false,
		"booksRead": int64(0),
		"warmth":    0.5,
		"greeting":  "hello",
	}
	if len(values) != len(want) {
		t.Fatalf("DefaultValues() has %d entries, want %d", len(values), len(want))
	}
	for k, w := range want {
		if values[k] != w {
			t.Errorf("DefaultValues()[%q] = %#v, want %#v", k, values[k], w)
		}
	}
}

func TestValidID(t *testing.T) {
	valid := []string{"a", "keeper", "go_shop", "page-1", "A1", strings.Repeat("x", MaxIDLength)}
	for _, id := range valid {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false, want true", id)
		}
	}
	invalid := []string{"", "bad id", "bad.id", "bad/id", "bad:1", "-lead", "_lead", strings.Repeat("x", MaxIDLength+1), "é"}
	for _, id := range invalid {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true, want false", id)
		}
	}
}
