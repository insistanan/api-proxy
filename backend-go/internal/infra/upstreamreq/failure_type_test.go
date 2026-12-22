package upstreamreq

import (
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/protocol/codec"
)

func TestClassifyResponseFailure_SeparatesReasonFromRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		kind   ResponseErrorKind
		reason string
	}{
		{429, `{"error":{"code":"insufficient_quota","message":"model is at capacity"}}`, ErrorCredential, "quota"},
		{429, `{"error":{"type":"authentication_error"}}`, ErrorCredential, "auth"},
		{429, `{"error":{"code":"content_policy_violation"}}`, ErrorRequestRejected, "content_policy"},
		{429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, ErrorRateLimited, "rate_limit"},
		{429, `{"error":{"message":"quota limit"}}`, ErrorUnknown, "rate_limit"},
		{429, `{"error":{"type":"rate_limit_error","message":"selected model is at capacity"}}`, ErrorRateLimited, "model_capacity"},
		{503, `selected model is at capacity`, ErrorUnknown, "model_capacity"},
		{503, `{"error":{"type":"overloaded_error","message":"model is at capacity"}}`, ErrorUnknown, "model_capacity"},
		{503, `{"error":{"code":"server_overloaded","type":"insufficient_quota","message":"model is at capacity"}}`, ErrorCredential, "quota"},
		{0, `{"type":"error","error":{"code":"insufficient_quota","message":"model is at capacity"}}`, ErrorCredential, "quota"},
		{0, `{"type":"response.failed","response":{"error":{"error":{"code":"insufficient_quota","message":"model is at capacity"}}}}`, ErrorUnknown, "quota"},
		{403, `{"error":{"type":"permission_error"}}`, ErrorUnknown, "upstream_forbidden"},
		{404, `not found`, ErrorUnknown, "upstream_not_found"},
		{404, `{"error":{"code":"model_not_found","param":"model"}}`, ErrorModelUnsupported, "model_unavailable"},
		{404, `{"error":{"code":"model_not_found","param":"file"}}`, ErrorRequestRejected, "invalid_request_error"},
		{500, `{"error":{"code":"do_request_failed"}}`, ErrorUnknown, "upstream_request_failed"},
		{502, `<!doctype html>`, ErrorUnknown, "upstream_bad_gateway"},
		{503, `{"error":{"type":"overloaded_error"}}`, ErrorUnknown, "upstream_overloaded"},
		{504, ``, ErrorUnknown, "upstream_gateway_timeout"},
		{200, `{"error":{"code":"new_provider_specific_value"}}`, ErrorUnknown, "error_envelope"},
		{200, `{"error":{"code":"context_length_exceeded","type":"invalid_request_error"}}`, ErrorRequestRejected, "context_length_exceeded"},
		{0, `{"type":"response.failed","response":{"error":{"code":"invalid_api_key"}}}`, ErrorCredential, "auth"},
		{0, `{"type":"response.failed","response":{"error":{"error":{"code":"quota_exceeded"}}}}`, ErrorUnknown, "quota"},
		{0, `{"code":"user_defined","message":"billing timeout"}`, ErrorUnknown, "stream_error"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			body := []byte(tc.body)
			failure := ClassifyResponseFailure(tc.status, body)
			require.Equal(t, tc.kind, failure.Kind)
			require.Equal(t, tc.kind, ClassifyResponseError(body))
			require.Equal(t, tc.reason, failure.Reason)
			require.Equal(t, tc.reason == "model_capacity", failure.ModelCapacity)
			require.Equal(t, failure.ModelCapacity, IsUpstreamModelCapacityErrorBody(body))
			require.Equal(t, IsEndpointFailure(tc.status, body), failure.EndpointFailure)
		})
	}
}

func TestIsResponseRejection_OnlyUsesExplicitEvidence(t *testing.T) {
	for _, tc := range []struct {
		body      string
		rejection bool
	}{
		{`{"error":{"code":"insufficient_quota"}}`, true},
		{`{"error":{"type":"permission_error"}}`, true},
		{`{"response":{"error":{"error":{"code":"model_not_found"}}}}`, true},
		{`{"error":{"message":"selected model is at capacity"}}`, true},
		{`{"error":{"message":"quota limit"}}`, false},
		{`{"error":{"type":"overloaded_error"}}`, false},
		{`{"error":{"code":"do_request_failed"}}`, false},
	} {
		body := []byte(tc.body)
		require.Equal(t, !tc.rejection, IsEndpointFailure(502, body), tc.body)
		require.Equal(t, tc.rejection, IsResponseRejection(errors.Join(codec.FailedEvent("", tc.body), io.ErrClosedPipe)), tc.body)
		require.Equal(t, tc.rejection, IsResponseRejection(&codec.ResponseEnvelopeError{Payload: body, Err: codec.ErrUnexpectedFormat}), tc.body)
	}
	require.False(t, IsResponseRejection(errors.New(`{"error":{"code":"insufficient_quota"}}`)))
}

func BenchmarkClassifyResponseFailure(b *testing.B) {
	body := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"rate limited"}}`)
	b.ReportAllocs()
	for b.Loop() {
		if failure := ClassifyResponseFailure(429, body); failure.Reason != "rate_limit" {
			b.Fatal(failure)
		}
	}
}
