package availability

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClassify_UsesAttemptEvidenceBeforeStatus(t *testing.T) {
	for _, tc := range []struct {
		status          int
		code, message   string
		outcome, reason string
	}{
		{200, "stream_incomplete", "", Failure, "stream_incomplete"},
		{502, "sse_truncated", "", Failure, "sse_truncated"},
		{504, "tls_handshake_timeout", "", Failure, "tls_handshake_timeout"},
		{200, "empty_response", "", Failure, "empty_response"},
		{200, ModelCapacity, "", RateLimited, ModelCapacity},
		{200, "downstream_write", "", Ignored, "downstream_write"},
		{503, "queue_full", "", Ignored, "queue_full"},
		{502, "client_cancelled", "", Ignored, "client_cancelled"},
		{429, "quota", "上游 429", Credential, "quota"},
		{429, "content_policy", "上游 429", Ignored, "content_policy"},
		{429, "rate_limit", "上游 429", RateLimited, "rate_limit"},
		{403, "upstream", "", Ignored, "upstream_forbidden"},
		{404, "upstream", "", Ignored, "upstream_not_found"},
		{404, "upstream", `{"error":{"code":"model_not_found"}}`, Unsupported, "model_unavailable"},
		{502, "auth", `{"error":{"code":"model_not_found"}}`, Credential, "auth"},
		{200, "", "", Ignored, "unclassified"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			outcome, reason := Classify(false, tc.status, tc.code, tc.message)
			require.Equal(t, tc.outcome, outcome)
			require.Equal(t, tc.reason, reason)
		})
	}
}
