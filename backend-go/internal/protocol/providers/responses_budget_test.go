package providers

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
)

func TestResponsesBuildRequest_ClaudeOutputBudget(t *testing.T) {
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "session.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	for _, tc := range []struct {
		name   string
		params map[string]string
		want   int64
	}{
		{"default", nil, 65536},
		{"channel", map[string]string{"max_tokens": "8192"}, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &config.UpstreamConfig{
				UpstreamIdentity:    config.UpstreamIdentity{ServiceType: "claude", BaseURL: "https://example.test"},
				UpstreamExtraParams: config.UpstreamExtraParams{ExtraParams: tc.params},
			}
			input := []byte(`{"model":"deepseek","input":"hello","reasoning":{"effort":"high"}}`)
			outcome, err := (&ResponsesProvider{SessionManager: manager}).BuildRequest(RequestInput{
				Ctx: context.Background(), Body: input, ConversationID: t.Name(),
			}, upstream, "key")
			require.NoError(t, err)
			body := assertRequestBodyReplay(t, outcome.Request)
			require.Equal(t, tc.want, gjson.GetBytes(body, "max_tokens").Int())
			thinking := gjson.GetBytes(body, "thinking.budget_tokens").Int()
			require.GreaterOrEqual(t, thinking, int64(1024))
			require.Less(t, thinking, tc.want)
			require.False(t, gjson.GetBytes(input, "max_tokens").Exists())
		})
	}
}
