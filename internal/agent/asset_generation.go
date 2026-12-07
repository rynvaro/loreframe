package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/rynvaro/axiom"
	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/axiom/store/memory"
	"github.com/rynvaro/axiom/tool"
	"github.com/rynvaro/loreframe/internal/assets"
)

// Only the isolated generation Run receives this capability.
const ToolGenerateAsset = "generate_asset"

const vectorMaxSteps = 6

var generateAssetSchema = []byte(`{
  "type":"object",
  "properties":{"groups":{"type":"array","items":{
    "type":"object","properties":{
      "name":{"type":"string"},
      "shapes":{"type":"array","items":{"type":"object","properties":{
        "kind":{"type":"string","enum":["rect","ellipse","line","polygon"]},
        "color":{"type":"string","description":"A literal #RRGGBB color."},
        "values":{"type":"array","items":{"type":"number"}}
      },"required":["kind","color","values"],"additionalProperties":false}}
    },"required":["name","shapes"],"additionalProperties":false
  }}},
  "required":["groups"],
  "additionalProperties":false
}`)

type generatedVectorTool struct {
	publish assets.VectorPublisher
}

func (t generatedVectorTool) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	if t.publish == nil {
		return "", &tool.PublicError{Message: "this attempt cannot publish"}
	}
	draw, err := assets.DecodeVector([]byte(call.Arguments))
	if err != nil {
		return "", &tool.PublicError{Message: "invalid drawing: use the documented shape grammar"}
	}
	item, err := t.publish(ctx, draw)
	if err != nil {
		var failure *assets.LibraryError
		if errors.As(err, &failure) && failure.Code == "invalid_input" {
			return "", &tool.PublicError{Message: "invalid drawing: check group names, dimensions, coordinates, and colors"}
		}
		return "", &tool.PublicError{Message: "this attempt could not publish the asset"}
	}
	out, err := json.Marshal(struct {
		CatalogID string `json:"catalogId"`
	}{item.CatalogID})
	return string(out), err
}

func (r *Runtime) GenerateVector(ctx context.Context, intent assets.GenerationIntent, publish assets.VectorPublisher) error {
	registry := tool.NewStaticRegistry()
	if err := registry.Register(domain.ToolDefinition{
		Name: ToolGenerateAsset, Description: "Submit one complete bounded drawing; the host may publish exactly one asset.",
		InputSchema: generateAssetSchema,
	}, generatedVectorTool{publish}); err != nil {
		return err
	}
	// An attempt owns its own Store, not an application Creator or
	// player session. There is no retained history after generation.
	var provider model.Model = r.CreatorModel(nil)
	if intent.DisableThinking {
		nonThinking, err := r.svgNonThinkingModel()
		if err != nil {
			return err
		}
		provider = nonThinking
	}
	observe := assets.SVGRunObserver(ctx)
	var output *vectorModelMetrics
	if observe != nil {
		output = &vectorModelMetrics{Model: provider}
		provider = output
	}
	kernel, err := axiom.NewKernel(provider, registry, memory.New())
	if err != nil {
		return err
	}
	instructions := "Draw one editable-as-data flat vector illustration matching the user's confirmed brief. " +
		"Use only generate_asset; do not propose story changes. Return between 1 and 20 ordered named groups, at most 80 shapes total. " +
		"Use exact requested anchor names as group names. Other groups need unique names using letters, numbers, underscores or hyphens. " +
		"Each shape has a #RRGGBB color and numeric values: rect [x,y,width,height], ellipse [centerX,centerY,radiusX,radiusY], " +
		"line [x1,y1,x2,y2] with one-pixel stroke, polygon [x1,y1,x2,y2,x3,y3,...] with 3–16 vertices. " +
		"Keep all geometry inside the user canvas, lines half a pixel from edges. Use absolute pixel coordinates. " +
		"Draw complete recognizable objects with simple layered geometry; never provide XML, text nodes or external references. " +
		"After a successful tool response stop. If rejected, correct once; don't invent an asset ID."
	input, err := intent.ModelInput()
	if err != nil {
		return err
	}
	agent := domain.AgentDefinition{
		ID: "loreframe-vector-generation", Instructions: instructions, ModelRef: r.cfg.ModelRef,
		AllowedTools: []string{ToolGenerateAsset}, FailureHistoryPolicy: domain.FailureHistoryIsolate,
		// Leave room for the drawing tool and the final model turn.
		DefaultLimits: domain.RunLimits{MaxSteps: vectorMaxSteps, Timeout: 70 * time.Second, InvocationTimeout: 60 * time.Second},
	}
	if err := ValidateInput(input); err != nil {
		return err
	}
	handle, err := kernel.Start(ctx, domain.RunRequest{SessionID: "standalone-vector", Agent: agent, Input: input})
	if err != nil {
		return err
	}
	if observe != nil {
		defer func() {
			readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
			defer cancel()
			snapshot, err := kernel.GetRun(readCtx, handle.Ref())
			var metrics assets.SVGRunMetrics
			if err == nil {
				metrics = vectorRunMetrics(snapshot.Steps)
			}
			metrics.ModelOutput = output.snapshot()
			observe(metrics)
		}()
	}
	result, err := WaitTerminal(ctx, handle)
	if err != nil {
		handle.Cancel()
		cleanup, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		_, _ = handle.Wait(cleanup)
		return err
	}
	if result.Status != domain.RunStatusCompleted {
		return vectorRunFailure(result.Failure)
	}
	return nil
}

func vectorRunMetrics(steps []domain.Step) assets.SVGRunMetrics {
	var metrics assets.SVGRunMetrics
	for _, step := range steps {
		timing := assets.SVGStepTiming{Model: step.Kind == domain.StepKindModel, Status: string(step.Status)}
		if !step.StartedAt.IsZero() && !step.EndedAt.IsZero() && !step.EndedAt.Before(step.StartedAt) {
			timing.Elapsed = step.EndedAt.Sub(step.StartedAt)
			timing.Complete = true
		}
		switch step.Kind {
		case domain.StepKindModel:
			metrics.ModelSteps++
			if step.Failure != nil {
				metrics.ModelFailures++
			}
			metrics.ModelTime += timing.Elapsed
			metrics.SlowestModel = max(metrics.SlowestModel, timing.Elapsed)
		case domain.StepKindTool:
			metrics.ToolSteps++
			if step.Failure != nil {
				metrics.ToolFailures++
			}
			metrics.ToolTime += timing.Elapsed
		default:
			continue
		}
		metrics.Steps = append(metrics.Steps, timing)
	}
	return metrics
}

func vectorRunFailure(failure *domain.RunError) error {
	if failure == nil {
		return errors.New("vector generation did not complete")
	}
	// The pinned kernel packs invocation deadlines into ErrorModel and
	// run deadlines into ErrorLimitExceeded, which also cover non-timeout
	// failures. Match only the kernel's fixed deadline diagnostics.
	if (failure.Code == domain.ErrorModel && failure.Message == "model invocation timed out") ||
		(failure.Code == domain.ErrorLimitExceeded && failure.Message == "run deadline exceeded") {
		return context.DeadlineExceeded
	}
	return failure
}

// WithGenerationSession couples a short authorization/publication
// operation to a live owning Creator session. It does not run the
// model while holding the session gate.
func (m *CreatorSessions) WithGenerationSession(workID, sessionID string, action func() error) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	m.mu.Unlock()
	if sess == nil || !sess.gate.TryLock() {
		return &assets.LibraryError{Code: "invalid_input"}
	}
	defer sess.gate.Unlock()
	if sess.closed || sess.cleanupFailed || sess.workID != workID {
		return &assets.LibraryError{Code: "invalid_input"}
	}
	return action()
}
