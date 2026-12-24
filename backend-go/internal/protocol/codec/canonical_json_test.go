package codec

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCanonicalJSON_ReturnsErrorsForInvalidValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"typed slice with NaN", []float64{math.NaN()}},
		{"raw number out of range", json.RawMessage(`1e999`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := CanonicalJSON(tc.value); err == nil || got != "" {
				t.Fatalf("无效 JSON 值产生了指纹：got=%q, err=%v", got, err)
			}
		})
	}
}
