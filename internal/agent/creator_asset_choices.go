package agent

import (
	"context"
	"encoding/json"
	"reflect"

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

// A choice must participate in the edit. Other resources may independently
// use other images; preview and approval still judge the proposal's intent.
func usesChosenAsset(base, candidate *work.WorkDefinition, id, role string) bool {
	if role == "" || role == "avatar" {
		for key, character := range candidate.Characters {
			prior := base.Characters[key]
			if candidate.Assets[character.AvatarAssetID].CatalogID == id &&
				(base.Assets[prior.AvatarAssetID].CatalogID != id || !reflect.DeepEqual(prior, character)) {
				return true
			}
		}
	}
	if role == "" || role == "object" {
		for key, page := range candidate.Pages {
			prior := elementsByID(base.Pages[key])
			for _, element := range page.Elements {
				old := prior[element.ID]
				if element.Kind == work.ElementImage && candidate.Assets[element.AssetID].CatalogID == id &&
					(base.Assets[old.AssetID].CatalogID != id || !reflect.DeepEqual(old, element)) {
					return true
				}
			}
		}
	}
	if role != "" && role != "background" {
		return false
	}

	chosenPages := make(map[string]bool)
	for key, page := range candidate.Pages {
		if candidate.Assets[page.Layout.BackgroundAssetID].CatalogID != id {
			continue
		}
		prior := base.Pages[key]
		if base.Assets[prior.Layout.BackgroundAssetID].CatalogID != id || !reflect.DeepEqual(prior, page) ||
			(candidate.EntryPageID == key && base.EntryPageID != key) {
			return true
		}
		chosenPages[key] = true
	}
	if len(chosenPages) == 0 {
		return false
	}

	// An attached action can affect its source scene or introduce a route
	// into a scene that already uses the chosen image. Unbound actions and
	// existing, unchanged routes are not evidence that the choice was used.
	for key, page := range candidate.Pages {
		prior := elementsByID(base.Pages[key])
		for _, element := range page.Elements {
			action, ok := candidate.Actions[element.ActionID]
			if !ok {
				continue
			}
			old := base.Actions[prior[element.ID].ActionID]
			if reflect.DeepEqual(old, action) {
				continue
			}
			if chosenPages[key] {
				return true
			}
			for _, effect := range action.Effects {
				if effect.Kind != work.EffectNavigate || !chosenPages[effect.PageID] {
					continue
				}
				existed := false
				for _, previous := range old.Effects {
					if previous.Kind == work.EffectNavigate && previous.PageID == effect.PageID {
						existed = true
						break
					}
				}
				if !existed {
					return true
				}
			}
		}
	}
	return false
}

func elementsByID(page work.Page) map[string]work.Element {
	byID := make(map[string]work.Element, len(page.Elements))
	for _, element := range page.Elements {
		byID[element.ID] = element
	}
	return byID
}
