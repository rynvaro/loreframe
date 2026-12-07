package assets

import (
	"context"
	"log"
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

func (d *svgDiagnostic) log(logger *log.Logger, id string, number int, start time.Time, status GenerationStatus, err error) {
	d.mu.Lock()
	run, validation, registration, publishFails := d.run, d.validation, d.registration, d.publishFails
	d.mu.Unlock()
	outcome, failure := status.Outcome.State, status.Outcome.Failure
	if err != nil {
		outcome, failure = "unknown", "status_unavailable"
	} else if failure == "" {
		failure = "none"
	}
	logger.Printf("SVG_DIAG operation=%s attempt=%d outcome=%s failure=%s total_ms=%d model_steps=%d model_failures=%d model_ms=%d slowest_model_ms=%d tool_steps=%d tool_failures=%d validation_calls=%d validation_failures=%d validation_ms=%d registration_calls=%d registration_failures=%d registration_ms=%d publish_failures=%d",
		id, number, outcome, failure, time.Since(start).Milliseconds(), run.ModelSteps, run.ModelFailures,
		run.ModelTime.Milliseconds(), run.SlowestModel.Milliseconds(), run.ToolSteps, run.ToolFailures,
		validation.count, validation.failures, validation.elapsed.Milliseconds(),
		registration.count, registration.failures, registration.elapsed.Milliseconds(), publishFails)
}
