package assets

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// WithDiagnosticLogger enables bounded local SVG timing summaries. Configure
// the generator before serving requests. A nil logger disables diagnostics.
func (g *Generator) WithDiagnosticLogger(logger *log.Logger) *Generator {
	g.diagnosticLogger = logger
	return g
}

type svgDiagnosticKey struct{}

// SVGRunMetrics contains timing and counts only, never Run content.
type SVGRunMetrics struct {
	ModelSteps, ModelFailures int
	ToolSteps, ToolFailures   int
	ModelTime, SlowestModel   time.Duration
	ToolTime                  time.Duration
	Steps                     []SVGStepTiming
	ModelOutput               []SVGModelOutput
}

// SVGStepTiming contains only the phase, status and observed elapsed time.
type SVGStepTiming struct {
	Model    bool
	Status   string
	Elapsed  time.Duration
	Complete bool
}

// SVGModelOutput keeps the presence of each measurement separate from zero.
type SVGModelOutput struct {
	FirstOutput          time.Duration
	FirstOutputObserved  bool
	OutputTokens         int64
	OutputTokensReported bool
}

type svgAttemptTiming struct {
	started, preflightDone, admitted, runDone, reconciled time.Time
}

type svgPhaseMetrics struct {
	count, failures int
	elapsed         time.Duration
}

type svgDiagnostic struct {
	mu           sync.Mutex
	run          SVGRunMetrics
	validation   svgPhaseMetrics
	registration svgPhaseMetrics
	publishFails int
}

// SVGRunObserver returns nil when SVG diagnostics are off. The producer can
// then avoid even reading its private Run snapshot for diagnostic purposes.
func SVGRunObserver(ctx context.Context) func(SVGRunMetrics) {
	diagnostic, _ := ctx.Value(svgDiagnosticKey{}).(*svgDiagnostic)
	if diagnostic == nil {
		return nil
	}
	return func(metrics SVGRunMetrics) {
		diagnostic.mu.Lock()
		defer diagnostic.mu.Unlock()
		diagnostic.run = metrics
	}
}

func (d *svgDiagnostic) recordPhase(registration bool, start time.Time, err error) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	phase := &d.validation
	if registration {
		phase = &d.registration
	}
	phase.count++
	phase.elapsed += time.Since(start)
	if err != nil {
		phase.failures++
	}
}

func (d *svgDiagnostic) recordPublish(err error) {
	if d == nil || err == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.publishFails++
}

func (d *svgDiagnostic) log(logger *log.Logger, id string, number int, timing svgAttemptTiming, status GenerationStatus, err error) {
	d.mu.Lock()
	run, validation, registration, publishFails := d.run, d.validation, d.registration, d.publishFails
	d.mu.Unlock()
	outcome, failure := status.Outcome.State, status.Outcome.Failure
	if err != nil {
		outcome, failure = "unknown", "status_unavailable"
	} else if failure == "" {
		failure = "none"
	}
	logger.Printf("SVG_DIAG operation=%s attempt=%d outcome=%s failure=%s total_ms=%.3f preflight_ms=%.3f admission_ms=%.3f run_ms=%.3f reconcile_ms=%.3f model_steps=%d model_failures=%d model_ms=%.3f slowest_model_ms=%.3f tool_steps=%d tool_failures=%d tool_ms=%.3f validation_calls=%d validation_failures=%d validation_ms=%.3f registration_calls=%d registration_failures=%d registration_ms=%.3f publish_failures=%d steps=%s model_output=%s",
		id, number, outcome, failure, svgMS(timing.reconciled.Sub(timing.started)),
		svgMS(timing.preflightDone.Sub(timing.started)), svgMS(timing.admitted.Sub(timing.preflightDone)),
		svgMS(timing.runDone.Sub(timing.admitted)), svgMS(timing.reconciled.Sub(timing.runDone)),
		run.ModelSteps, run.ModelFailures, svgMS(run.ModelTime), svgMS(run.SlowestModel),
		run.ToolSteps, run.ToolFailures, svgMS(run.ToolTime),
		validation.count, validation.failures, svgMS(validation.elapsed),
		registration.count, registration.failures, svgMS(registration.elapsed), publishFails, svgStepSequence(run.Steps), svgModelOutputSequence(run.ModelOutput))
}

func svgMS(elapsed time.Duration) float64 {
	return float64(elapsed) / float64(time.Millisecond)
}

func svgStepSequence(steps []SVGStepTiming) string {
	if len(steps) == 0 {
		return "-"
	}
	// Bound the line even if a future producer reports more steps.
	var out strings.Builder
	for i, step := range steps[:min(len(steps), 6)] {
		if i != 0 {
			out.WriteByte(',')
		}
		phase := "tool"
		if step.Model {
			phase = "model"
		}
		status := step.Status
		switch status {
		case "succeeded", "failed", "cancelled", "running":
		default:
			status = "unknown"
		}
		fmt.Fprintf(&out, "%d:%s:%s:", i+1, phase, status)
		if step.Complete {
			fmt.Fprintf(&out, "%.3f", svgMS(step.Elapsed))
		} else {
			out.WriteByte('-')
		}
	}
	return out.String()
}

// svgModelOutputSequence lists model invocations only, not tool step ordinals.
func svgModelOutputSequence(calls []SVGModelOutput) string {
	if len(calls) == 0 {
		return "-"
	}
	var out strings.Builder
	for i, call := range calls[:min(len(calls), 6)] {
		if i != 0 {
			out.WriteByte(',')
		}
		fmt.Fprintf(&out, "%d:", i+1)
		if call.FirstOutputObserved {
			fmt.Fprintf(&out, "%.3f", svgMS(call.FirstOutput))
		} else {
			out.WriteByte('-')
		}
		out.WriteByte(':')
		if call.OutputTokensReported {
			fmt.Fprintf(&out, "%d", call.OutputTokens)
		} else {
			out.WriteByte('-')
		}
	}
	return out.String()
}
