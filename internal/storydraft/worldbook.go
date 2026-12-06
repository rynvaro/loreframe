package storydraft

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

const (
	MaxInitialEntries  = 3
	MaxInitialKeywords = 5
)

// InitialEntry is author input, not a Work resource. An incomplete row can be
// saved as-is; only normalization at confirmation assigns Work semantics.
type InitialEntry struct {
	Keywords []string `json:"keywords,omitempty"`
	Content  string   `json:"content"`
}

// Clone returns independently owned draft fields for publication or retention.
func (c Content) Clone() Content {
	c.InitialWorldbook = slices.Clone(c.InitialWorldbook)
	for i, row := range c.InitialWorldbook {
		c.InitialWorldbook[i].Keywords = slices.Clone(row.Keywords)
	}
	return c
}

func fieldError(path, message string) error {
	return &work.ValidationError{Phase: work.PhaseOperation, Details: []work.FieldError{{Path: path, Code: work.CodeInvalidInput, Message: message}}}
}

func checkInitialWorldbook(rows []InitialEntry) error {
	if len(rows) > MaxInitialEntries {
		return fieldError("content.initialWorldbook", "at most three initial worldbook entries are allowed")
	}
	for i, row := range rows {
		root := fmt.Sprintf("content.initialWorldbook[%d]", i)
		if len(row.Keywords) > MaxInitialKeywords {
			return fieldError(root+".keywords", "at most five keyword slots are allowed")
		}
		for j, kw := range row.Keywords {
			if !validDraftText(kw, work.MaxKeywordLength) {
				return fieldError(fmt.Sprintf("%s.keywords[%d]", root, j), "keyword is invalid or too long")
			}
		}
		if !validDraftText(row.Content, work.MaxTextLength) {
			return fieldError(root+".content", "setting text is invalid or too long")
		}
	}
	return nil
}

// initialWorldbook is the single conversion path for complete starter rows.
func initialWorldbook(rows []InitialEntry) (map[string]work.WorldbookEntry, error) {
	if err := checkInitialWorldbook(rows); err != nil {
		return nil, err
	}
	out := make(map[string]work.WorldbookEntry, len(rows))
	for i, row := range rows {
		text := strings.TrimSpace(row.Content)
		words := make([]string, 0, len(row.Keywords))
		for _, raw := range row.Keywords {
			kw := strings.TrimSpace(raw)
			if kw != "" && !slices.Contains(words, kw) {
				words = append(words, kw)
			}
		}
		if text == "" && len(words) == 0 {
			continue
		}
		root := fmt.Sprintf("content.initialWorldbook[%d]", i)
		if len(words) == 0 {
			return nil, fieldError(root+".keywords", "add at least one trigger word")
		}
		if text == "" {
			return nil, fieldError(root+".content", "add setting text")
		}
		out[fmt.Sprintf("initial_lore_%d", len(out)+1)] = work.WorldbookEntry{Enabled: true, Keywords: words, Content: text}
	}
	return out, nil
}
