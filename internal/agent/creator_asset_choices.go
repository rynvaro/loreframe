package agent

import (
	"context"
	"encoding/json"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

const (
	maxCreatorChoiceCards = 6
	// Fits inside the existing 4 KiB outcome envelope reserve.
	maxChoiceWireBytes = 3 * 1024
)

// CreatorAssetChoice is display data for a completed answer's actual
// tool results. It is not parsed from the model's reply.
type CreatorAssetChoice struct {
	CatalogID string `json:"catalogId"`
	Name      string `json:"name"`
	Style     string `json:"style,omitempty"`
	ImageURL  string `json:"imageUrl"`
}

func unavailableAssetChoice() error {
	return creatorError("invalid_input", "asset choice is no longer available; search again", domain.RunRef{}, "")
}

func (s *CreatorService) assetChoices(ctx context.Context, workID string, snap domain.RunSnapshot) []CreatorAssetChoice {
	type key struct{ step, call string }
	calls := make(map[key]bool)
	var latest *domain.ToolResult
	for _, msg := range snap.Transcript {
		if msg.RunID != snap.Ref.RunID {
			continue
		}
		for _, call := range msg.ToolCalls {
			if call.Name == ToolSearchAssets {
				calls[key{msg.ModelStepID, call.ID}] = true
			}
		}
		if result := msg.ToolResult; result != nil && calls[key{result.ModelStepID, result.CallID}] {
			latest = result
		}
	}
	if latest == nil || latest.Failure != nil {
		return nil
	}
	var page creatorSearchPage
	if err := json.Unmarshal([]byte(latest.Text), &page); err != nil {
		return nil
	}
	var choices []CreatorAssetChoice
	for _, hit := range page.Items {
		if len(choices) == maxCreatorChoiceCards {
			break
		}
		// Verify scope again before emitting a controlled display URL.
		item, err := s.catalog.AuthoringDetail(ctx, workID, hit.CatalogID)
		if err != nil {
			continue
		}
		name := item.Name
		if name == "" {
			name = item.CatalogID
		}
		batch := append(choices, CreatorAssetChoice{item.CatalogID, name, item.Style, item.ImageURL})
		if data, err := json.Marshal(batch); err != nil || len(data) > maxChoiceWireBytes {
			break
		}
		choices = batch
	}
	return choices
}

// offeredAsset is checked under the live Creator session gate. The
// retained answer, not tool/model text supplied by the client, binds
// the choice to this session and its saved base.
func (s *creatorSession) offeredAsset(baseRevision string, selection *work.CreatorSelection) bool {
	for _, answer := range s.requests {
		if answer.kind != CreatorOutcomeAnswer || answer.ref.RunID != selection.AnswerRunID ||
			answer.choiceBaseRevision != baseRevision {
			continue
		}
		for _, offered := range answer.choices {
			if offered.CatalogID == selection.ID {
				return true
			}
		}
	}
	return false
}

type assetSlot struct {
	role, catalogID string
}

func visualAssetSlots(def *work.WorkDefinition) map[string]assetSlot {
	slots := make(map[string]assetSlot)
	for id, c := range def.Characters {
		if art := def.Assets[c.AvatarAssetID].CatalogID; art != "" {
			slots["character/"+id] = assetSlot{"avatar", art}
		}
	}
	for id, page := range def.Pages {
		if art := def.Assets[page.Layout.BackgroundAssetID].CatalogID; art != "" {
			slots["background/"+id] = assetSlot{"background", art}
		}
		for _, el := range page.Elements {
			if art := def.Assets[el.AssetID].CatalogID; el.Kind == work.ElementImage && art != "" {
				slots["object/"+id+"/"+el.ID] = assetSlot{"object", art}
			}
		}
	}
	return slots
}

func usesChosenAsset(base, candidate *work.WorkDefinition, id, role string) bool {
	prior := visualAssetSlots(base)
	found := false
	for slot, next := range visualAssetSlots(candidate) {
		if next == prior[slot] || (role != "" && next.role != role) {
			continue
		}
		if next.catalogID != id {
			return false
		}
		found = true
	}
	return found
}
