package storydraft

import (
	"context"
	"errors"
	"sync"
	"time"
)

type GenerationService struct {
	repo    GenerationRepository
	prepare Prepare
	acquire func() (func(), bool)
	mu      sync.Mutex
	live    map[string]liveGeneration
}
type liveGeneration struct {
	attempt string
	cancel  context.CancelFunc
}

func NewGenerationService(repo GenerationRepository, prepare Prepare, acquire func() (func(), bool)) *GenerationService {
	return &GenerationService{repo: repo, prepare: prepare, acquire: acquire, live: make(map[string]liveGeneration)}
}
func generationMissing(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == CodeGenerationMissing
}
func (s *GenerationService) annotate(g Generation) Generation {
	g.Interrupted = g.Status == Pending && s.live[g.DraftID].attempt != g.Attempt
	return g
}
func (s *GenerationService) Read(ctx context.Context, id, rid string) (Generation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.repo.ReadGeneration(ctx, id, rid)
	return s.annotate(g), err
}
func (s *GenerationService) Latest(ctx context.Context, id string) (*Generation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.repo.LatestGeneration(ctx, id)
	if generationMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g = s.annotate(g)
	return &g, nil
}

func (s *GenerationService) Start(ctx context.Context, id, rid string, i Intent, resume bool) (Generation, error) {
	// The local gate pairs durable admission with the in-memory attempt handle.
	// Never keep it across provider execution or publication.
	s.mu.Lock()
	prior, err := s.repo.FindGeneration(ctx, id, rid, i)
	if err == nil && (prior.Status != Pending || !resume || s.live[id].attempt == prior.Attempt) {
		prior = s.annotate(prior)
		s.mu.Unlock()
		return prior, nil
	}
	if err != nil && (!generationMissing(err) || resume) {
		s.mu.Unlock()
		return Generation{}, err
	}
	if s.live[id].cancel != nil {
		s.mu.Unlock()
		return Generation{}, &Error{Code: CodeGenerationBusy, Message: "another generation is still running"}
	}
	if s.prepare == nil {
		s.mu.Unlock()
		return Generation{}, &Error{Code: CodeModelUnavailable, Message: "story draft generation requires a configured model"}
	}
	produce, err := s.prepare(ctx, i)
	if err != nil {
		s.mu.Unlock()
		return Generation{}, err
	}
	release := func() {}
	if s.acquire != nil {
		var ok bool
		if release, ok = s.acquire(); !ok {
			s.mu.Unlock()
			return Generation{}, &Error{Code: CodeCapacity, Message: "model run capacity is exhausted"}
		}
	}
	g, start, err := s.repo.BeginGeneration(ctx, id, rid, i, resume)
	if err != nil || !start {
		g = s.annotate(g)
		s.mu.Unlock()
		release()
		return g, err
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	s.live[id] = liveGeneration{g.Attempt, cancel}
	s.mu.Unlock()
	releaseAttempt := sync.OnceFunc(func() {
		cancel()
		s.mu.Lock()
		delete(s.live, id)
		s.mu.Unlock()
		release()
	})
	defer releaseAttempt()
	suggestion, err := produce(attemptCtx, func(ref RunRef) error {
		ok, e := s.repo.RecordGenerationRun(attemptCtx, g, ref)
		if e != nil {
			return e
		}
		if !ok {
			return context.Canceled
		}
		return nil
	})
	// An interrupted client request must not accidentally publish uncommitted
	// work. Leave pending intent for explicit recovery. Cancellation that won
	// the transaction race is already durable and is returned as such.
	finishCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	if ctx.Err() != nil {
		releaseAttempt()
		return s.Read(finishCtx, id, rid)
	}
	if err != nil {
		code := "model_failed"
		if errors.Is(err, ErrInvalidSuggestion) {
			code = "invalid_suggestion"
		} else if errors.Is(err, ErrGenerationBudget) {
			code = "context_too_large"
		}
		return s.repo.FinishGeneration(finishCtx, g, nil, code)
	}
	return s.repo.FinishGeneration(finishCtx, g, &suggestion, "")
}

var (
	ErrInvalidSuggestion = errors.New("story draft model did not stage a valid suggestion")
	ErrGenerationBudget  = errors.New("story draft provider request exceeds the configured context budget; shorten the brief or check the configured model limit")
)

func (s *GenerationService) Cancel(ctx context.Context, id, rid string) (Generation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.repo.CancelGeneration(ctx, id, rid)
	if err == nil && g.Status == Cancelled && s.live[id].attempt == g.Attempt {
		s.live[id].cancel()
	}
	return g, err
}

// StopAfterTransition is best-effort early interruption after durable discard
// or confirmation has already fenced publication. It never changes the
// terminal result or turns an already committed transition into a failure.
func (s *GenerationService) StopAfterTransition(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if live := s.live[id]; live.cancel != nil {
		live.cancel()
	}
}
