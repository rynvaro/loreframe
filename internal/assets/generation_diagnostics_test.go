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
