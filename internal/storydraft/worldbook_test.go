package storydraft

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

func TestStoryDraftCanonicalEmptyAndCopy(t *testing.T) {
	plain, err := EncodeContent(Content{Title: "<海边>"})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := EncodeContent(Content{Title: "<海边>", InitialWorldbook: []InitialEntry{}})
	if err != nil || !bytes.Equal(plain, empty) || bytes.Contains(empty, []byte("initialWorldbook")) {
		t.Fatalf("empty %s != %s: %v", plain, empty, err)
	}
	original := Content{InitialWorldbook: []InitialEntry{{Keywords: []string{" lighthouse ", "", "lighthouse", "LOW TIDE"}, Content: "  At low tide, a door appears. "}, {Content: " "}}}
	copied := original.Clone()
	copied.InitialWorldbook[0].Keywords[0] = "changed"
	copied.InitialWorldbook[1].Content = "changed"
	if original.InitialWorldbook[0].Keywords[0] != " lighthouse " || original.InitialWorldbook[1].Content != " " {
		t.Fatal("copy changed original")
	}
	out, err := initialWorldbook(original.InitialWorldbook)
	if err != nil || len(out) != 1 {
		t.Fatalf("normalize: %+v %v", out, err)
	}
	row := out["initial_lore_1"]
	if !row.Enabled || row.When != nil || strings.Join(row.Keywords, "|") != "lighthouse|LOW TIDE" || row.Content != "At low tide, a door appears." {
		t.Fatalf("wrong Work entry: %+v", row)
	}
	if original.InitialWorldbook[0].Content != "  At low tide, a door appears. " {
		t.Fatal("normalizing mutated draft")
	}
}

func TestStoryDraftEncodedContentBudget(t *testing.T) {
	// ASCII controls and HTML-sensitive characters expand to six bytes when
	// encoded. A valid legacy draft at all field limits must still fit.
	legacy := Content{Brief: strings.Repeat("<", MaxBriefBytes), Title: strings.Repeat("&", work.MaxNameLength),
		CharacterName: strings.Repeat(">", work.MaxNameLength), CharacterPersona: strings.Repeat("\x01", work.MaxTextLength),
		Opening: strings.Repeat("<", work.MaxTextLength)}
	if data, err := EncodeContent(legacy); err != nil || len(data) < 72<<10 {
		t.Fatalf("legacy: %d %v", len(data), err)
	}
	legacy.InitialWorldbook = []InitialEntry{{Keywords: []string{"海边"}, Content: strings.Repeat("<", work.MaxTextLength)}}
	_, err := EncodeContent(legacy)
	var e *work.ValidationError
	if !errors.As(err, &e) || len(e.Details) != 1 || e.Details[0].Path != "content" {
		t.Fatalf("aggregate size error: %v", err)
	}
	legacy.InitialWorldbook[0].Content = strings.Repeat("海", work.MaxTextLength/3)
	if _, err := EncodeContent(legacy); err != nil {
		t.Fatalf("multibyte draft below encoded limit: %v", err)
	}
}

func TestStoryDraftWorldbookBoundsAndPartialErrors(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		rows       []InitialEntry
	}{
		{"too many", "content.initialWorldbook", make([]InitialEntry, 4)},
		{"keywords", "content.initialWorldbook[0].keywords", []InitialEntry{{Keywords: make([]string, 6)}}},
		{"keyword bytes", "content.initialWorldbook[0].keywords[0]", []InitialEntry{{Keywords: []string{strings.Repeat("海", 22)}}}},
		{"text bytes", "content.initialWorldbook[0].content", []InitialEntry{{Content: strings.Repeat("海", 1366)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := EncodeContent(Content{InitialWorldbook: tc.rows})
			assertInitialPath(t, err, tc.path)
		})
	}
	for _, tc := range []struct {
		row  InitialEntry
		path string
	}{
		{InitialEntry{Content: "A partial setting."}, "content.initialWorldbook[0].keywords"},
		{InitialEntry{Keywords: []string{"sea"}}, "content.initialWorldbook[0].content"},
	} {
		if _, err := EncodeContent(Content{InitialWorldbook: []InitialEntry{tc.row}}); err != nil {
			t.Fatalf("cannot save partial row: %v", err)
		}
		_, err := initialWorldbook([]InitialEntry{tc.row})
		assertInitialPath(t, err, tc.path)
	}
}

func assertInitialPath(t *testing.T, err error, want string) {
	t.Helper()
	var e *work.ValidationError
	if !errors.As(err, &e) || len(e.Details) != 1 || e.Details[0].Path != want {
		t.Fatalf("expected path %q: %v", want, err)
	}
}
