package storydraft

import (
	"context"
	"strings"
)

const (
	Pending               = "pending"
	Succeeded             = "succeeded"
	Stale                 = "stale"
	Failed                = "failed"
	Cancelled             = "cancelled"
	CodeGenerationMissing = "draft_generation_not_found"
	CodeGenerationBusy    = "draft_generation_busy"
	CodeModelUnavailable  = "draft_model_unavailable"
)

type Intent struct {
	ExpectedVersion         int64  `json:"expectedVersion"`
	Brief                   string `json:"brief"`
	IncludeInitialWorldbook bool   `json:"includeInitialWorldbook"`
}

func (i Intent) Validate() error {
	if i.ExpectedVersion < 1 {
		return fieldError("expectedVersion", "expectedVersion must be positive")
	}
	if !validDraftText(i.Brief, MaxBriefBytes) || strings.TrimSpace(i.Brief) == "" {
		return fieldError("brief", "enter a nonempty brief of at most 4096 bytes")
	}
	return nil
}

type RunRef struct {
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
}

type Generation struct {
	DraftID                 string   `json:"draftId"`
	RequestID               string   `json:"requestId"`
	Status                  string   `json:"status"`
	ExpectedVersion         int64    `json:"expectedVersion"`
	IncludeInitialWorldbook bool     `json:"includeInitialWorldbook"`
	ResumeIntent            *Intent  `json:"resumeIntent,omitempty"`
	PublishedVersion        int64    `json:"publishedVersion,omitempty"`
	Suggestion              *Content `json:"suggestion,omitempty"`
	ErrorCode               string   `json:"errorCode,omitempty"`
	RunRef                  *RunRef  `json:"runRef,omitempty"`
	Interrupted             bool     `json:"interrupted,omitempty"`
	// Attempt is the persisted publication fence, never a wire field.
	Attempt string `json:"-"`
}

type GenerationRepository interface {
	FindGeneration(context.Context, string, string, Intent) (Generation, error)
	ReadGeneration(context.Context, string, string) (Generation, error)
	LatestGeneration(context.Context, string) (Generation, error)
	BeginGeneration(context.Context, string, string, Intent, bool) (Generation, bool, error)
	RecordGenerationRun(context.Context, Generation, RunRef) (bool, error)
	FinishGeneration(context.Context, Generation, *Content, string) (Generation, error)
	CancelGeneration(context.Context, string, string) (Generation, error)
}

// Prepare performs checks which do not invoke the model. The returned
// producer stages a suggestion only; the repository publishes it.
type Prepare func(context.Context, Intent) (Producer, error)
type Producer func(context.Context, func(RunRef) error) (Content, error)

// ValidateSuggestion does not validate preserved partial manual worldbook rows;
// these are deliberately absent from the staged candidate when opt-out is used.
func ValidateSuggestion(content Content, include bool) error {
	if !include && len(content.InitialWorldbook) != 0 {
		return fieldError("initialWorldbook", "worldbook suggestions were not requested")
	}
	if _, err := EncodeContent(content); err != nil {
		return err
	}
	for _, row := range content.InitialWorldbook {
		if strings.TrimSpace(row.Content) == "" {
			return fieldError("initialWorldbook", "every suggested setting needs text")
		}
	}
	_, err := content.InitialDefinition()
	return err
}
