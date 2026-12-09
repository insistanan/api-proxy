package llmgate

import (
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func TestCallModelSelectionModes(t *testing.T) {
	upstream := &config.UpstreamConfig{UpstreamModelRouting: config.UpstreamModelRouting{
		DefaultModel: "channel-default", ModelMapping: map[string][]string{
			"alias": {"actual"}, "actual": {"must-not-map-again"},
		},
	}}
	for _, test := range []struct {
		name  string
		mode  ModelSelectionMode
		model string
		want  string
	}{
		{"channel-default", ModelChannelDefault, "alias", "channel-default"},
		{"explicit-mapping", ModelMapped, "alias", "actual"},
		{"empty-explicit-uses-channel", ModelMapped, "", "channel-default"},
		{"actual-model-skips-mapping", ModelResolved, " actual ", "actual"},
		{"actual-model-required", ModelResolved, "", ""},
		{"unknown-mode-rejected", "invalid", "alias", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			model, ok := resolveCallModel(Prompt{Model: test.model, ModelMode: test.mode}, upstream)
			require.Equal(t, test.want, model)
			require.Equal(t, test.want != "", ok)
			require.Equal(t, "channel-default", upstream.DefaultModel)
			require.Equal(t, []string{"must-not-map-again"}, upstream.ModelMapping["actual"])
		})
	}
}
