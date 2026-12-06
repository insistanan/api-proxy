package providers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestToolResultImagesFollowToolMessagesForChat(t *testing.T) {
	assistant := types.ClaudeMessage{Role: "assistant", Content: []interface{}{
		map[string]interface{}{"type": "tool_use", "id": "t1", "name": "snap", "input": map[string]interface{}{}},
		map[string]interface{}{"type": "tool_use", "id": "t2", "name": "snap", "input": map[string]interface{}{}},
	}}
	user := types.ClaudeMessage{Role: "user", Content: []interface{}{
		map[string]interface{}{"type": "tool_result", "tool_use_id": "t1", "content": []interface{}{
			map[string]interface{}{"type": "text", "text": "see"},
			map[string]interface{}{"type": "image", "source": map[string]interface{}{"type": "base64", "media_type": "image/png", "data": "AQID"}},
		}},
		map[string]interface{}{"type": "tool_result", "tool_use_id": "t2", "content": "plain"},
	}}
	messages, err := (&OpenAIProvider{}).convertMessages(&types.ClaudeRequest{Messages: []types.ClaudeMessage{assistant, user}}, false)
	require.NoError(t, err)
	var roles []string
	for _, message := range messages {
		roles = append(roles, message.Role)
	}
	require.Equal(t, []string{"assistant", "tool", "tool", "user"}, roles)
	require.Contains(t, messages[1].Content, "see")
	require.NotContains(t, messages[1].Content, "AQID")
	encoded, err := json.Marshal(messages[3])
	require.NoError(t, err)
	raw := string(encoded)
	require.Contains(t, gjson.Get(raw, "content.0.text").String(), "t1")
	require.Equal(t, "data:image/png;base64,AQID", gjson.Get(raw, "content.1.image_url.url").String())
}
