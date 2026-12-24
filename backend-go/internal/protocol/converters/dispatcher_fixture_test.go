package converters

import (
	"encoding/json"
	"insistanan/api-proxy/internal/protocol/types"
)

func convertChatResponseFixture(response map[string]interface{}, sessionID string) (*types.ResponsesResponse, error) {
	body, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	return ConvertUpstreamResponseToResponses("openai", nil, body, sessionID)
}
