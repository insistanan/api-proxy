package clients

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenCodeModel_ThinkingSignature(t *testing.T) {
	fields := openCodeProviderFields(openCodeFormatV2)
	for _, pkg := range []string{"@opencode/ai/providers/anthropic", "@opencode/ai/providers/anthropic-compatible", "@opencode/ai/providers/zai-coding-plan/messages", "aisdk:@ai-sdk/anthropic"} {
		require.Equal(t, "messages", fields.protocolForPackage(pkg))
		require.Equal(t, pkg, fields.packageForProtocol("messages", pkg))
	}
	model := map[string]any{"compatibility": map[string]any{"extension": true}}
	for _, mode := range []string{"allow", "require", "inherit"} {
		model = mergeOpenCodeV2Model(model, SaveOpenCodeModel{ThinkingSignature: mode})
		compat := objectValue(model["compatibility"])
		require.Equal(t, true, compat["extension"])
		if mode == "inherit" {
			require.NotContains(t, compat, "requireSignature")
		} else {
			require.Equal(t, mode == "require", compat["requireSignature"])
		}
		model = mergeOpenCodeV2Model(model, SaveOpenCodeModel{})
		views := openCodeModelViews(map[string]any{"m": model}, openCodeFormatV2)
		require.Equal(t, mode, views[0].ThinkingSignature)
		require.NotContains(t, views[0].Options, "compatibility")
	}
	invalid := map[string]any{"compatibility": map[string]any{"requireSignature": "false"}}
	require.ErrorContains(t, validateOpenCodeModelShape(invalid, "m", fields), "compatibility.requireSignature")
	for _, tc := range []struct{ protocol, mode string }{{"messages", "invalid"}, {"chat", "allow"}} {
		provider := SaveOpenCodeProvider{ID: "provider", Protocol: tc.protocol, Models: []SaveOpenCodeModel{{Key: "m", ThinkingSignature: tc.mode}}}
		require.ErrorContains(t, validateOpenCodeRequest(SaveOpenCodeConfigRequest{Providers: []SaveOpenCodeProvider{provider}}), "历史思考签名")
	}
}

func TestMergeOpenCodeProviders_KeepAPIKeyAcrossFormats(t *testing.T) {
	v1, v2 := openCodeProviderFields(openCodeFormatV1), openCodeProviderFields(openCodeFormatV2)
	for _, test := range []struct {
		name         string
		source, dest openCodeFields
		existing     map[string]interface{}
	}{
		{"V1 to V2", v1, v2, map[string]interface{}{
			"npm":     "@ai-sdk/openai-compatible",
			"options": map[string]interface{}{"apiKey": "original-secret", "baseURL": "https://old.example/v1", "headers": map[string]interface{}{"X-Old": "1"}},
		}},
		{"V2 to V1", v2, v1, map[string]interface{}{
			"package":  "aisdk:@ai-sdk/openai-compatible",
			"settings": map[string]interface{}{"apiKey": "original-secret", "baseURL": "https://old.example/v1"},
			"headers":  map[string]interface{}{"X-Old": "1"},
		}},
		{"V2 to V2", v2, v2, map[string]interface{}{
			"package":  "aisdk:@ai-sdk/openai-compatible",
			"settings": map[string]interface{}{"apiKey": "original-secret", "baseURL": "https://old.example/v1"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			merged := mergeOpenCodeProviders(map[string]interface{}{"route": test.existing}, []SaveOpenCodeProvider{{
				ID: "route", Protocol: "chat", BaseURL: "https://new.example/v1", APIKeyAction: "keep",
			}}, test.source, test.dest)
			provider := objectValue(merged["route"])
			options := objectValue(provider[test.dest.options])
			require.Equal(t, "original-secret", options["apiKey"])
			require.Equal(t, "https://new.example/v1", options["baseURL"])
			require.NotContains(t, test.dest.headers(provider, options), "headers")
			if test.source != test.dest {
				require.NotContains(t, provider, test.source.options)
				require.NotContains(t, provider, test.source.sdk)
			}
		})
	}
}

func TestMergeOpenCodeModel_MigratesV2ModelToV1(t *testing.T) {
	merged := mergeOpenCodeModel(map[string]interface{}{
		"modelID":      "native-model",
		"settings":     map[string]interface{}{"temperature": 0.4},
		"capabilities": map[string]interface{}{"input": []interface{}{"text"}},
		"variants": []interface{}{map[string]interface{}{
			"id": "high", "settings": map[string]interface{}{"reasoningEffort": "high", "budget": 8}, "extension": true,
		}},
		"limit": map[string]interface{}{"context": float64(1000)},
	}, SaveOpenCodeModel{
		Key: "model", APIModelID: "native-model", ContextLimit: 1000,
		Options:  map[string]interface{}{"temperature": 0.4, "attachment": false},
		Variants: map[string]SaveOpenCodeVariant{"high": {ReasoningEffort: "high"}},
	})
	for _, key := range []string{"modelID", "settings", "capabilities"} {
		require.NotContains(t, merged, key)
	}
	require.Equal(t, "native-model", merged["id"])
	require.Equal(t, map[string]interface{}{"temperature": 0.4, "attachment": false}, merged["options"])
	require.Equal(t, map[string]interface{}{
		"high": map[string]interface{}{"reasoningEffort": "high", "budget": 8, "extension": true},
	}, merged["variants"])
}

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
