package agent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/loreframe/internal/assets"
)

// vectorModelMetrics observes normalized output only for a diagnosed SVG Run.
// It never retains text, tool arguments, or provider frames.
type vectorModelMetrics struct {
	model.Model
	mu    sync.Mutex
	calls []assets.SVGModelOutput
}

func (m *vectorModelMetrics) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	start := time.Now()
	m.mu.Lock()
	index := len(m.calls)
	if index >= vectorMaxSteps {
		m.mu.Unlock()
		return m.Model.Stream(ctx, req)
	}
	m.calls = append(m.calls, assets.SVGModelOutput{})
	m.mu.Unlock()

	stream, err := m.Model.Stream(ctx, req)
	if err != nil {
		return stream, err
	}
	return &vectorModelStream{Stream: stream, metrics: m, index: index, started: start}, nil
}

func (m *vectorModelMetrics) snapshot() []assets.SVGModelOutput {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

type vectorModelStream struct {
	model.Stream
	metrics *vectorModelMetrics
	index   int
	started time.Time
}

func (s *vectorModelStream) Next(ctx context.Context) (model.Event, error) {
	ev, err := s.Stream.Next(ctx)
	if err != nil {
		return ev, err
	}
	switch {
	case ev.Kind == model.ModelEventTextDelta && ev.TextDelta != "",
		ev.Kind == model.ModelEventToolArgumentsDelta && ev.ArgumentsDelta != "":
		elapsed := time.Since(s.started)
		s.metrics.mu.Lock()
		m := &s.metrics.calls[s.index]
		if !m.FirstOutputObserved {
			m.FirstOutput = elapsed
			m.FirstOutputObserved = true
		}
		s.metrics.mu.Unlock()
	case ev.Kind == model.ModelEventCompleted && ev.Usage != nil && ev.Usage.OutputTokens != nil:
		s.metrics.mu.Lock()
		m := &s.metrics.calls[s.index]
		m.OutputTokens = *ev.Usage.OutputTokens
		m.OutputTokensReported = true
		s.metrics.mu.Unlock()
	}
	return ev, nil
}
