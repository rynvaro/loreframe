package work

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func loadBase(t *testing.T) *WorkDefinition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "valid-full.json"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := Decode(data)
	if err != nil {
		t.Fatalf("decode base: %v", err)
	}
	if err := Validate(def, nil); err != nil {
		t.Fatalf("base must be structurally valid: %v", err)
	}
	return def
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// firstPage returns a deterministic existing page ID.
func firstPage(t *testing.T, def *WorkDefinition) string {
	t.Helper()
	ids := make([]string, 0, len(def.Pages))
	for id := range def.Pages {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		t.Fatal("base has no pages")
	}
	sort.Strings(ids)
	return ids[0]
}

func mustOps(t *testing.T, src string) []Operation {
	t.Helper()
	ops, err := DecodeOperations([]byte(src))
	if err != nil {
		t.Fatalf("decode operations: %v", err)
	}
	return ops
}

func firstDetail(t *testing.T, err error) FieldError {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Details) == 0 {
		t.Fatalf("want ValidationError with details, got %v", err)
	}
	return ve.Details[0]
}

func TestDecodeOperationsRejects(t *testing.T) {
	cases := map[string]struct {
		src  string
		code string
	}{
		"not array":     {`{"op":"set_title","title":"x"}`, CodeMalformedRequest},
		"empty":         {`[]`, CodeInvalidInput},
		"unknown op":    {`[{"op":"delete_page","id":"p"}]`, CodeInvalidInput},
		"missing op":    {`[{"title":"x"}]`, CodeInvalidInput},
		"missing field": {`[{"op":"set_title"}]`, CodeInvalidInput},
		"extra field":   {`[{"op":"set_title","title":"x","id":"y"}]`, CodeInvalidInput},
		"unknown field": {`[{"op":"set_title","title":"x","bogus":1}]`, CodeInvalidInput},
		"null field":    {`[{"op":"set_title","title":null}]`, CodeInvalidInput},
		"duplicate key": {`[{"op":"set_title","title":"a","title":"b"}]`, CodeDuplicateKey},
		"trailing data": {`[{"op":"set_title","title":"x"}] []`, CodeMalformedRequest},
		"page elements": {`[{"op":"upsert_page","id":"p","page":{"title":"t","layout":{"kind":"chat"},"elements":[]}}]`, CodeInvalidInput},
		"malformed":     {`[{"op":`, CodeMalformedRequest},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeOperations([]byte(tc.src))
			if err == nil {
				t.Fatal("want error")
			}
			if d := firstDetail(t, err); d.Code != tc.code {
				t.Fatalf("code = %s, want %s (%s)", d.Code, tc.code, d.Message)
			}
		})
	}
}

func titleBatch(n int) []byte {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"op":"set_title","title":"x"}`)
	}
	b.WriteString("]")
	return []byte(b.String())
}

func TestDecodeOperationsBatchLimit(t *testing.T) {
	if MaxOperations != 64 {
		t.Fatalf("MaxOperations = %d, want 64 (D7 section 9)", MaxOperations)
	}
	ops, err := DecodeOperations(titleBatch(MaxOperations))
	if err != nil {
		t.Fatalf("batch at limit: %v", err)
	}
	if len(ops) != MaxOperations {
		t.Fatalf("decoded %d operations, want %d", len(ops), MaxOperations)
	}

	_, err = DecodeOperations(titleBatch(MaxOperations + 1))
	if err == nil {
		t.Fatal("want batch size error")
	}
	d := firstDetail(t, err)
	if d.Code != CodeInvalidInput || d.Path != "operations" {
		t.Fatalf("detail = %+v, want invalid_input at operations", d)
	}
	if !strings.Contains(d.Message, "65") || !strings.Contains(d.Message, "64") {
		t.Fatalf("message %q should name count and limit", d.Message)
	}
}

// paddedBatch returns a valid one-operation batch of exactly n bytes,
// padded with trailing whitespace inside the array.
func paddedBatch(t *testing.T, n int) []byte {
	t.Helper()
	const head = `[{"op":"set_title","title":"x"}`
	if n < len(head)+1 {
		t.Fatalf("paddedBatch: n = %d too small", n)
	}
	return []byte(head + strings.Repeat(" ", n-len(head)-1) + "]")
}

func TestDecodeOperationsByteLimit(t *testing.T) {
	if MaxOperationBatchBytes != 1<<20-4<<10 {
		t.Fatalf("MaxOperationBatchBytes = %d, want 1 MiB - 4 KiB (D7 section 9)", MaxOperationBatchBytes)
	}
	if _, err := DecodeOperations(paddedBatch(t, MaxOperationBatchBytes)); err != nil {
		t.Fatalf("batch at byte limit: %v", err)
	}
	_, err := DecodeOperations(paddedBatch(t, MaxOperationBatchBytes+1))
	if err == nil {
		t.Fatal("want byte limit error")
	}
	d := firstDetail(t, err)
	if d.Code != CodeRequestTooLarge || d.Path != "operations" {
		t.Fatalf("detail = %+v, want request_too_large at operations", d)
	}
}

func TestDecodeOperationsReportsAllProblems(t *testing.T) {
	_, err := DecodeOperations([]byte(`[{"op":"nope"},{"op":"set_title","title":"ok"},{"op":"set_title"}]`))
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Details) != 2 {
		t.Fatalf("want 2 details, got %v", err)
	}
	if ve.Details[0].Path != "operations[0]" || ve.Details[1].Path != "operations[2].title" {
		t.Fatalf("unexpected paths: %+v", ve.Details)
	}
}

func TestDecodeOperationsMissingCharacterID(t *testing.T) {
	_, err := DecodeOperations([]byte(`[{"op":"upsert_character","character":{"name":"Brook","persona":"A bookseller."}}]`))
	d := firstDetail(t, err)
	if d.Code != CodeInvalidInput || d.Path != "operations[0].id" || !d.MissingRequiredOperationField() {
		t.Fatalf("detail = %+v, want missing required operation id", d)
	}
}

func TestApplyBatchSetTitleDoesNotMutateBase(t *testing.T) {
	base := loadBase(t)
	before := mustMarshal(t, base)
	cand, err := ApplyBatch(base, mustOps(t, `[{"op":"set_title","title":"Renamed"}]`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cand.Title != "Renamed" {
		t.Fatalf("title = %q", cand.Title)
	}
	if !bytes.Equal(before, mustMarshal(t, base)) {
		t.Fatal("base was mutated")
	}
}

func TestApplyBatchRejectsInvalidCandidateAtomically(t *testing.T) {
	base := loadBase(t)
	before := mustMarshal(t, base)
	ops := mustOps(t, `[{"op":"set_title","title":"Renamed"},{"op":"set_entry_page","pageId":"no_such_page"}]`)
	cand, err := ApplyBatch(base, ops, nil)
	if err == nil || cand != nil {
		t.Fatalf("want rejection, got cand=%v err=%v", cand, err)
	}
	if !bytes.Equal(before, mustMarshal(t, base)) {
		t.Fatal("base was mutated by rejected batch")
	}
}

func TestApplyBatchReferencesResolvedOnFinalCandidate(t *testing.T) {
	base := loadBase(t)
	src := base.Pages[firstPage(t, base)]
	header := mustMarshal(t, PageHeader{Title: "New page", Layout: src.Layout})
	// Reference first, create second: only the final candidate is validated.
	ops := mustOps(t, fmt.Sprintf(`[{"op":"set_entry_page","pageId":"p_new"},{"op":"upsert_page","id":"p_new","page":%s}]`, header))
	cand, err := ApplyBatch(base, ops, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cand.EntryPageID != "p_new" {
		t.Fatalf("entry = %q", cand.EntryPageID)
	}
	if p := cand.Pages["p_new"]; p.Elements == nil || len(p.Elements) != 0 {
		t.Fatalf("new page elements = %#v, want empty non-nil", p.Elements)
	}
}

func TestApplyBatchUpsertPageKeepsElements(t *testing.T) {
	base := loadBase(t)
	id := firstPage(t, base)
	src := base.Pages[id]
	header := mustMarshal(t, PageHeader{Title: "Retitled", Layout: src.Layout})
	cand, err := ApplyBatch(base, mustOps(t, fmt.Sprintf(`[{"op":"upsert_page","id":%q,"page":%s}]`, id, header)), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := cand.Pages[id]
	if got.Title != "Retitled" {
		t.Fatalf("title = %q", got.Title)
	}
	if !bytes.Equal(mustMarshal(t, got.Elements), mustMarshal(t, src.Elements)) {
		t.Fatal("elements changed")
	}
}

func TestApplyBatchRemoveElement(t *testing.T) {
	base := loadBase(t)
	var pageID, elemID string
	ids := make([]string, 0, len(base.Pages))
	for id := range base.Pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if els := base.Pages[id].Elements; len(els) > 0 {
			pageID, elemID = id, els[0].ID
			break
		}
	}
	if pageID == "" {
		t.Skip("base has no elements")
	}
	n := len(base.Pages[pageID].Elements)
	ops := mustOps(t, fmt.Sprintf(`[{"op":"remove_element","pageId":%q,"elementId":%q}]`, pageID, elemID))
	cand, err := ApplyBatch(base, ops, nil)
	if err != nil {
		t.Fatalf("removing %s/%s from the valid fixture: %v", pageID, elemID, err)
	}
	if len(cand.Pages[pageID].Elements) != n-1 || elementIndex(cand.Pages[pageID].Elements, elemID) >= 0 {
		t.Fatal("element not removed")
	}
	if len(base.Pages[pageID].Elements) != n {
		t.Fatal("base elements mutated")
	}
}

func TestApplyBatchLocalTargetErrors(t *testing.T) {
	base := loadBase(t)
	id := firstPage(t, base)
	cases := map[string]struct{ src, path string }{
		"remove missing page":    {`[{"op":"remove_element","pageId":"nope","elementId":"e"}]`, "operations[0].pageId"},
		"remove missing element": {fmt.Sprintf(`[{"op":"set_title","title":"x"},{"op":"remove_element","pageId":%q,"elementId":"no_such_el"}]`, id), "operations[1].elementId"},
		"upsert on missing page": {`[{"op":"upsert_element","pageId":"nope","element":{"id":"t1","kind":"text","text":"hi"}}]`, "operations[0].pageId"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ApplyBatch(base, mustOps(t, tc.src), nil)
			d := firstDetail(t, err)
			if d.Path != tc.path || d.Code != CodeInvalidReference {
				t.Fatalf("got %+v, want path %s code %s", d, tc.path, CodeInvalidReference)
			}
		})
	}
}

func TestApplyBatchNilBase(t *testing.T) {
	if _, err := ApplyBatch(nil, mustOps(t, `[{"op":"set_title","title":"x"}]`), nil); err == nil {
		t.Fatal("want error")
	}
}
