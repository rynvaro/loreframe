package work

import (
	"errors"
	"strings"
	"testing"
)

func phaseOf(t *testing.T, err error) string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want *ValidationError, got %v", err)
	}
	return ve.Phase
}

// Review P2: every validation error carries the phase that selects its
// D7 envelope; a detail code alone is not enough.
func TestErrorPhases(t *testing.T) {
	base := loadBase(t)
	apply := func(src string) error {
		ops, err := DecodeOperations([]byte(src))
		if err != nil {
			return err
		}
		_, err = ApplyBatch(base, ops, nil)
		return err
	}
	decodeOps := func(src []byte) error {
		_, err := DecodeOperations(src)
		return err
	}
	decodeDoc := func(src []byte) error {
		_, err := Decode(src)
		return err
	}
	_, diffErr := ComputeDiff(denseDef(t, "a"), denseDef(t, "b"))
	cases := []struct {
		name, phase, code string
		err               error
	}{
		{"batch over byte limit", PhaseRequest, CodeRequestTooLarge, decodeOps(paddedBatch(t, MaxOperationBatchBytes+1))},
		{"batch not JSON", PhaseRequest, CodeMalformedRequest, decodeOps([]byte(`[{"op":`))},
		{"batch duplicate key", PhaseRequest, CodeDuplicateKey, decodeOps([]byte(`[{"op":"set_title","title":"a","title":"b"}]`))},
		{"document over byte limit", PhaseRequest, CodeRequestTooLarge, decodeDoc(make([]byte, MaxWorkBytes+1))},
		{"document not JSON", PhaseRequest, CodeMalformedRequest, decodeDoc([]byte(`{"title":`))},
		{"empty batch", PhaseOperation, CodeInvalidInput, decodeOps([]byte(`[]`))},
		{"unknown operation", PhaseOperation, CodeInvalidInput, apply(`[{"op":"delete_page","id":"p"}]`)},
		{"invalid target id", PhaseOperation, CodeInvalidInput, apply(`[{"op":"upsert_variable","id":"bad id","variable":{"type":"boolean","default":true}}]`)},
		{"missing target", PhaseCandidate, CodeInvalidReference, apply(`[{"op":"remove_element","pageId":"chat","elementId":"nope"}]`)},
		{"dangling final reference", PhaseCandidate, CodeInvalidReference, apply(`[{"op":"set_entry_page","pageId":"nope"}]`)},
		{"invalid_input detail on a candidate", PhaseCandidate, CodeInvalidInput, apply(`[{"op":"set_title","title":""}]`)},
		{"diff over limit", PhaseCandidate, CodeDiffTooLarge, diffErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("want error")
			}
			if got := phaseOf(t, tc.err); got != tc.phase {
				t.Fatalf("phase = %q, want %q (%v)", got, tc.phase, tc.err)
			}
			if d := firstDetail(t, tc.err); d.Code != tc.code {
				t.Fatalf("code = %s, want %s (%s)", d.Code, tc.code, d.Message)
			}
		})
	}
}

// Review P1-1: identifier fields are checked at the operation boundary;
// whether a target exists stays an application or final-candidate check.
func TestOperationTargetIDs(t *testing.T) {
	long := strings.Repeat("a", MaxIDLength+1)
	cases := map[string]struct{ src, path string }{
		"resource id":   {`[{"op":"upsert_character","id":"bad id","character":{"name":"N","persona":"P"}}]`, "operations[0].id"},
		"page id":       {`[{"op":"set_entry_page","pageId":"bad/id"}]`, "operations[0].pageId"},
		"empty page id": {`[{"op":"remove_element","pageId":"","elementId":"motto"}]`, "operations[0].pageId"},
		"element id":    {`[{"op":"remove_element","pageId":"chat","elementId":"` + long + `"}]`, "operations[0].elementId"},
		"element body":  {`[{"op":"upsert_element","pageId":"chat","element":{"id":"bad id","kind":"text","text":"x"}}]`, "operations[0].element.id"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeOperations([]byte(tc.src))
			d := firstDetail(t, err)
			if d.Path != tc.path || d.Code != CodeInvalidInput || phaseOf(t, err) != PhaseOperation {
				t.Fatalf("got %+v phase %q, want operation-phase invalid_input at %s", d, phaseOf(t, err), tc.path)
			}
			if strings.Contains(d.Message, "bad") || strings.Contains(d.Message, long) {
				t.Fatalf("message echoes the untrusted value: %q", d.Message)
			}
		})
	}
}
