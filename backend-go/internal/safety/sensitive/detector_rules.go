package sensitive

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

func validateDetectorRules(kind string, selected, allowed []string) error {
	for i, rule := range selected {
		switch {
		case strings.TrimSpace(rule) == "":
			return fmt.Errorf("%s规则名不能为空", kind)
		case !slices.Contains(allowed, rule):
			return fmt.Errorf("不支持的%s规则 %q", kind, rule)
		case slices.Contains(selected[:i], rule):
			return fmt.Errorf("%s规则 %q 重复", kind, rule)
		}
	}
	return nil
}

func selectDetectorRules[T any](rules []T, selected []string, name func(T) string) []T {
	var result []T
	for _, rule := range rules {
		if slices.Contains(selected, name(rule)) {
			result = append(result, rule)
		}
	}
	return result
}

type detectorHit[T any] struct {
	value T
	rule  string
}

func sortDetectorHits[T interface{ extent() (int, int) }](hits []detectorHit[T]) {
	// Equal spans keep the configured detector's rule order.
	slices.SortStableFunc(hits, func(a, b detectorHit[T]) int {
		startA, endA := a.value.extent()
		startB, endB := b.value.extent()
		if startA != startB {
			return cmp.Compare(startA, startB)
		}
		return cmp.Compare(endB, endA)
	})
}

func maskDetectorHits[T any](text string, matches []T, parts func(T) (int, int, string)) (string, []T) {
	if len(matches) == 0 {
		return text, nil
	}
	var builder strings.Builder
	builder.Grow(len(text))
	last := 0
	for _, match := range matches {
		start, end, replacement := parts(match)
		builder.WriteString(text[last:start])
		builder.WriteString(replacement)
		last = end
	}
	builder.WriteString(text[last:])
	return builder.String(), matches
}
