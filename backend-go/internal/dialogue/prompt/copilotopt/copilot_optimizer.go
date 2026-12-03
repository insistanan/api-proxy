package copilotopt

import (
	"insistanan/api-proxy/internal/protocol/prompt"
	"net/http"
)

const SubagentMarker = prompt.SubagentMarker

type CopilotClassification = prompt.CopilotClassification

func ClassifyRequest(body []byte, beta, compact, subagent bool) CopilotClassification {
	return prompt.ClassifyRequest(body, beta, compact, subagent)
}
func MergeToolResults(body []byte) ([]byte, bool) { return prompt.MergeToolResults(body) }
func ApplyCopilotHeaders(headers http.Header, classification CopilotClassification) {
	prompt.ApplyCopilotHeaders(headers, classification)
}
