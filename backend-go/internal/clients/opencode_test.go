package clients

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenCodeModelViews_NormalizeV1AndV2(t *testing.T) {
	for _, test := range []struct {
		name         string
		format       string
		model        map[string]interface{}
		wantID       string
		wantEffort   string
		wantOptions  map[string]interface{}
		wantVariants map[string]OpenCodeVariantView
	}{
		{
			name:   "V1 map options and variants",
			format: openCodeFormatV1,
			model: map[string]interface{}{
				"id": "legacy-model", "options": map[string]interface{}{"reasoningEffort": "medium", "temperature": 0.4},
				"variants": map[string]interface{}{"high": map[string]interface{}{"reasoningEffort": "high"}},
			},
			wantID: "legacy-model", wantEffort: "medium",
			wantOptions:  map[string]interface{}{"temperature": 0.4},
			wantVariants: map[string]OpenCodeVariantView{"high": {ReasoningEffort: "high"}},
		},
		{
			name:   "V2 native settings capabilities and variants",
			format: openCodeFormatV2,
			model: map[string]interface{}{
				"id": "legacy-model", "modelID": "native-model",
				"settings": map[string]interface{}{"reasoningEffort": "high", "temperature": 0.4},
				"capabilities": map[string]interface{}{
					"input": []interface{}{"text", "image"}, "output": []interface{}{"text"},
				},
				"variants": []interface{}{map[string]interface{}{
					"id": "xhigh", "settings": map[string]interface{}{"reasoningEffort": "xhigh"}, "extension": true,
				}},
			},
			wantID: "native-model", wantEffort: "high",
			wantOptions: map[string]interface{}{
				"temperature": 0.4, "attachment": true,
				"modalities": map[string]interface{}{"input": []string{"text", "image"}, "output": []string{"text"}},
			},
			wantVariants: map[string]OpenCodeVariantView{"xhigh": {ReasoningEffort: "xhigh"}},
		},
		{
			name:   "V2 legacy fields fallback",
			format: openCodeFormatV2,
			model: map[string]interface{}{
				"id": "legacy-model", "settings": map[string]interface{}{},
				"options":  map[string]interface{}{"reasoningEffort": "low", "temperature": 0.2},
				"variants": map[string]interface{}{"low": map[string]interface{}{"reasoningEffort": "low"}},
			},
			wantID: "legacy-model", wantEffort: "low",
			wantOptions:  map[string]interface{}{"temperature": 0.2},
			wantVariants: map[string]OpenCodeVariantView{"low": {ReasoningEffort: "low"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			views := openCodeModelViews(map[string]interface{}{"model": test.model}, test.format)
			require.Len(t, views, 1)
			require.Equal(t, test.wantID, views[0].APIModelID)
			require.Equal(t, test.wantEffort, views[0].DefaultReasoningEffort)
			require.Equal(t, test.wantOptions, views[0].Options)
			require.Equal(t, test.wantVariants, views[0].Variants)
		})
	}
}
