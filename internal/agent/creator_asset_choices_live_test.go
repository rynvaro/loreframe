package agent

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

// Opt-in: one paid generation and two Creator turns against the
// configured provider, using only a disposable synthetic catalog.
func TestLiveAssetChoiceAndVector(t *testing.T) {
	if os.Getenv("LOREFRAME_LIVE_ASSET_CHOICES") != "1" {
		t.Skip("set LOREFRAME_LIVE_ASSET_CHOICES=1 to run the paid asset acceptance")
	}
	apiKey, model := os.Getenv("LLM_API_KEY"), os.Getenv("LLM_MODEL")
	if apiKey == "" || model == "" {
		t.Skip("LLM_MODEL and LLM_API_KEY must be configured locally")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f := newDiscoveryFixture(t, ctx)
	rt, err := NewRuntime(ProviderConfig{BaseURL: os.Getenv("LLM_BASE_URL"), APIKey: apiKey, ModelRef: model})
	if err != nil {
		t.Fatal("could not configure the live provider")
	}
	gate := admission.NewGate(admission.Config{})
	generator := assets.NewGenerator(f.library, rt.GenerateVector, nil, gate.TryAcquireRun)
	const category = "fixture seaside beach"
	plan := assets.GenerationIntent{
		Brief: "Draw a clean simple flat seaside scene: pale sky, blue ocean, yellow sand and a small rectangular hut door. Use one group named door for the door rectangle. Canvas 300 by 180. Register it with the drawing tool.",
		Constraints: assets.GenerationConstraints{Width: 300, Height: 180, AnchorNames: []string{"door"},
			Metadata: assets.Metadata{Name: "Fixture Sunset Beach", Role: "background", Category: category, Style: "Flat illustration"}},
	}
	result, err := generator.Generate(ctx, "", "", "live-coast-svg", plan)
	if err != nil || result.Outcome.State != "committed" || result.Outcome.Asset == nil {
		t.Fatalf("live SVG was not committed (state=%q)", result.Outcome.State)
	}
	art := result.Outcome.Asset
	if _, ok := art.Anchors["door"]; !ok {
		t.Fatal("the registered SVG did not contain its verified door mark")
	}
	f.upload(t, ctx, "", "Fixture-Pixel-Beach", category, "Pixel art")
	base := f.work(t, ctx, "Seaside test")
	creator, err := NewCreatorService(rt, f.works, f.store, f.catalog)
	if err != nil {
		t.Fatal("could not configure the Creator")
	}
	sessions, err := NewCreatorSessions(creator, rt, gate, nil, 0, nil)
	if err != nil {
		t.Fatal("could not configure Creator sessions")
	}
	session, err := sessions.Create(ctx, base.WorkID, "live-coast-session")
	if err != nil {
		t.Fatal("could not open the test Creator session")
	}
	find := CreatorMessageInput{WorkID: base.WorkID, BaseRevisionID: base.ID, RequestID: "live-coast-discover",
		Input: "Find background images in the exact category 'fixture seaside beach' using search_assets; show two options and ask me to choose. Do not propose or change anything yet."}
	reply, err := sessions.SendMessage(ctx, session, find)
	if err != nil || reply == nil || reply.Kind != CreatorOutcomeAnswer || reply.Proposal != nil || len(reply.AssetChoices) < 2 {
		t.Fatal("live search did not return two grounded choices without a proposal")
	}
	picked := find
	picked.RequestID = "live-coast-choice"
	picked.Input = "Use my selected image as the background of a new scene called Beach. On the existing chat page add a button called Go to beach and its action navigating to the new scene. Use the asset's real aspect ratio. Return one proposal; do not apply it."
	picked.Selection = &work.CreatorSelection{Kind: "catalog_asset", ID: art.CatalogID, AnswerRunID: reply.Ref.RunID}
	out, err := sessions.SendMessage(ctx, session, picked)
	if err != nil || out == nil || out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil {
		t.Fatal("live model did not return a validated scene proposal using the chosen image")
	}
	if !usesChosenAsset(base.Definition, out.Proposal.Candidate, art.CatalogID, "background") {
		t.Fatal("live proposal used a different asset")
	}
	candidate := out.Proposal.Candidate
	button := false
	for _, element := range candidate.Pages["chat"].Elements {
		if element.Kind != work.ElementButton || element.Label != "Go to beach" {
			continue
		}
		for _, effect := range candidate.Actions[element.ActionID].Effects {
			if page, ok := candidate.Pages[effect.PageID]; effect.Kind == work.EffectNavigate && ok &&
				candidate.Assets[page.Layout.BackgroundAssetID].CatalogID == art.CatalogID {
				button = true
			}
		}
	}
	if !button {
		t.Fatal("live proposal lacks the requested chat button leading to the selected beach")
	}
	head, err := f.works.Work(ctx, base.WorkID)
	if err != nil || head.HeadRevisionID != base.ID {
		t.Fatal("live choice changed the saved head without approval")
	}
	t.Logf("live generation asset=%s revision=%s proposal=%s", art.CatalogID, base.ID, out.Proposal.ID)
}
