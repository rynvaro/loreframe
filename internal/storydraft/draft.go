// Package storydraft defines the bounded, pre-work initialization aggregate.
package storydraft

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/work"
)

const (
	Active          = "active"
	Discarded       = "discarded"
	Converted       = "converted"
	MaxDrafts       = 128
	MaxOperations   = 2048
	MaxBriefBytes   = 4096
	MaxContentBytes = 96 << 10
	MaxReceiptBytes = 100 << 10

	CodeNotFound        = "draft_not_found"
	CodeNotActive       = "draft_not_active"
	CodeVersionConflict = "draft_version_conflict"
	CodeCapacity        = "capacity_exceeded"
)

type Content struct {
	Brief            string         `json:"brief"`
	Title            string         `json:"title"`
	CharacterName    string         `json:"characterName"`
	CharacterPersona string         `json:"characterPersona"`
	Opening          string         `json:"opening"`
	AvatarCatalogID  string         `json:"avatarCatalogId,omitempty"`
	InitialWorldbook []InitialEntry `json:"initialWorldbook,omitempty"`
}

type Draft struct {
	ID         string    `json:"draftId"`
	Version    int64     `json:"version"`
	State      string    `json:"state"`
	Content    Content   `json:"content"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
	WorkID     string    `json:"workId,omitempty"`
	RevisionID string    `json:"revisionId,omitempty"`
}

type Repository interface {
	CreateDraft(context.Context, string) (Draft, error)
	ListDrafts(context.Context) ([]Draft, error)
	ReadDraft(context.Context, string) (Draft, error)
	SaveDraft(context.Context, string, string, int64, Content) (Draft, error)
	DiscardDraft(context.Context, string, string, int64) (Draft, error)
	ConfirmDraft(context.Context, string, string, int64) (Draft, error)
}

// EncodeContent validates and encodes the bounded editor values. Keep the
// existing field order and omit the optional empty array to retain #96's
// exact empty-worldbook fingerprint and receipt representation.
func EncodeContent(c Content) ([]byte, error) {
	for _, f := range []struct {
		name, value string
		max         int
	}{
		{"brief", c.Brief, MaxBriefBytes}, {"title", c.Title, work.MaxNameLength},
		{"characterName", c.CharacterName, work.MaxNameLength},
		{"characterPersona", c.CharacterPersona, work.MaxTextLength}, {"opening", c.Opening, work.MaxTextLength},
	} {
		if !validDraftText(f.value, f.max) {
			return nil, work.NewRepositoryError(work.CodeInvalidInput, f.name+" is invalid or too long")
		}
	}
	if c.AvatarCatalogID != "" && !work.ValidID(c.AvatarCatalogID) {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "avatarCatalogId is not a valid catalog ID")
	}
	if err := checkInitialWorldbook(c.InitialWorldbook); err != nil {
		return nil, err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeStorageFailed, "encode story draft content")
	}
	if len(data) > MaxContentBytes {
		return nil, fieldError("content", "encoded draft content exceeds 96 KiB")
	}
	return data, nil
}

func validDraftText(value string, max int) bool {
	return len(value) <= max && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func (c Content) InitialDefinition() (*work.WorkDefinition, error) {
	def, err := work.BuildInitialDefinition(work.CreateWorkInput{
		Title: strings.TrimSpace(c.Title), CharacterName: strings.TrimSpace(c.CharacterName),
		CharacterPersona: c.CharacterPersona, OpeningText: c.Opening, AvatarCatalogID: c.AvatarCatalogID,
	})
	if err != nil {
		return nil, err
	}
	def.Worldbook, err = initialWorldbook(c.InitialWorldbook)
	if err != nil {
		return nil, err
	}
	return def, nil
}

// Error describes a draft lifecycle conflict without echoing authored content.
type Error struct {
	Code           string
	Message        string
	CurrentVersion int64
}

func (e *Error) Error() string { return e.Message }
