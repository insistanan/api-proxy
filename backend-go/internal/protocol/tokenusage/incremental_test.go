package tokenusage

import (
	"strings"
	"testing"
)

func TestIncrementalEstimatorMatchesWholeText(t *testing.T) {
	var ascii strings.Builder
	for b := 0; b < 128; b++ {
		ascii.WriteString(strings.Repeat(string(rune(b)), 8))
	}
	for _, text := range []string{ascii.String(), "hello 世界\u00a0🙂\tend", "a\xff\xe4\xb8"} {
		for split := 0; split <= len(text); split++ {
			var estimator IncrementalEstimator
			_, _ = estimator.WriteString(text[:split])
			_, _ = estimator.WriteString(text[split:])
			if got, want := estimator.Tokens(), EstimateTokens(text); got != want {
				t.Fatalf("split %d: got %d, want %d for %q", split, got, want, text)
			}
		}
	}
}
