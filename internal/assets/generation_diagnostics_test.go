package assets

import (
	"strings"
	"testing"
	"time"
)

func TestSVGStepSequenceSanitizesLabelsAndUsesSubMillisecondPrecision(t *testing.T) {
	steps := []SVGStepTiming{
		{Model: true, Status: "succeeded", Elapsed: 1387 * time.Microsecond, Complete: true},
		{Status: "failed", Elapsed: 124 * time.Microsecond, Complete: true},
		{Model: true, Status: "running"},
		{Status: "not-a-real-status\nsecret"},
	}
	if got, want := svgStepSequence(steps), "1:model:succeeded:1.387,2:tool:failed:0.124,3:model:running:-,4:tool:unknown:-"; got != want {
		t.Fatalf("sequence = %q, want %q", got, want)
	}
	steps = append(steps, steps...)
	if got := strings.Split(svgStepSequence(steps), ","); len(got) != 6 {
		t.Fatalf("unbounded step trace: %v", got)
	}
}

func TestSVGModelOutputSequenceDistinguishesMissingAndZero(t *testing.T) {
	calls := []SVGModelOutput{
		{FirstOutput: 1387 * time.Microsecond, FirstOutputObserved: true, OutputTokens: 321, OutputTokensReported: true},
		{FirstOutputObserved: true, OutputTokensReported: true},
		{},
	}
	if got, want := svgModelOutputSequence(calls), "1:1.387:321,2:0.000:0,3:-:-"; got != want {
		t.Fatalf("model output = %q, want %q", got, want)
	}
	if got := svgModelOutputSequence(nil); got != "-" {
		t.Fatalf("empty model output = %q, want dash", got)
	}
	calls = append(append(calls, calls...), SVGModelOutput{})
	if got := strings.Split(svgModelOutputSequence(calls), ","); len(got) != 6 {
		t.Fatalf("unbounded model output: %v", got)
	}
}
