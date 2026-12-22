package proxycore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/search"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestResponseFailureType_SeparatesRetryFromCause(t *testing.T) {
	notification := &types.DownstreamWriteError{Err: context.DeadlineExceeded}
	for _, tc := range []struct {
		err    error
		code   string
		action responseProcessingAction
	}{
		{context.Canceled, "client_cancelled", responseProcessingClientCancelled},
		{notification, "downstream_write", responseProcessingClientCancelled},
		{NewRetrySameCandidateError(codec.ErrEmptyResponse), "empty_response", responseProcessingRetryCandidate},
		{NewRetrySameCandidateError(codec.CheckStreamCompletion(t.Context(), false, io.EOF)), "stream_incomplete", responseProcessingRetryCandidate},
		{NewRetrySameCandidateError(codec.ErrModelCapacity), "model_capacity", responseProcessingRetryCandidate},
		{NewRetrySameCandidateError(errors.New("other")), "response_processing", responseProcessingRetryCandidate},
		{providers.NewUpstreamStreamFailedError(true, `{"error":{"message":"model is at capacity"}}`), "model_capacity", responseProcessingRetryCandidate},
		{codec.FailedEvent("error: ", `{"error":{"message":"model is at capacity"}}`), "model_capacity", responseProcessingChannelFailure},
		{errors.Join(codec.ErrInvalidEvent, notification), "sse_invalid", responseProcessingChannelFailure},
		{fmt.Errorf("%w: %w: %w", codec.ErrTruncatedEvent, httpclient.ErrStreamIdleTimeout, notification), "stream_idle_timeout", responseProcessingChannelFailure},
	} {
		t.Run(tc.code, func(t *testing.T) {
			err := fmt.Errorf("delivery: %w", tc.err)
			require.Equal(t, tc.code, responseFailureType(err))
			require.Equal(t, tc.action, classifyResponseProcessingError(err, false).action)
			require.NotEqual(t, responseProcessingRetryCandidate, classifyResponseProcessingError(err, true).action)
		})
	}
}

func TestSearchResponse_LogsBusinessCodeWithoutReturningBody(t *testing.T) {
	for _, tc := range []struct {
		upstream, client   int
		body, reason, code string
	}{
		{429, 429, `{"error":{"code":"insufficient_quota","message":"private detail"}}`, "quota", "rate_limit"},
		{403, 502, `{"error":{"type":"authentication_error"}}`, "auth", "upstream_denied"},
		{502, 502, "private detail", "upstream_bad_gateway", "upstream_error"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			body := &countedResponseBody{Reader: strings.NewReader(tc.body)}
			entry := &metrics.RequestLogEntry{}
			resp := &http.Response{StatusCode: tc.upstream, Body: body, ContentLength: int64(len(tc.body))}
			_, failure := searchResponse(ctx, resp, cancel, search.Query{}, config.SearchChannel{}, conversion.SearchOperation{}, entry)
			require.True(t, body.closed)
			require.NotNil(t, failure)
			require.Equal(t, tc.client, failure.Status)
			require.Equal(t, tc.code, failure.Code)
			require.NotContains(t, failure.Message, "private detail")
			require.Equal(t, tc.upstream, entry.UpstreamStatusCode)
			require.Equal(t, tc.reason, entry.ErrorType)
		})
	}
}

func TestCommittedStreamFailure_PreservesCauseWithoutReplay(t *testing.T) {
	incomplete := codec.CheckStreamCompletion(t.Context(), false, io.EOF)
	conversion := fmt.Errorf("%w：不支持多个候选", codec.ErrResponseConversion)
	quota := codec.FailedEvent("error: ", `{"error":{"code":"insufficient_quota"}}`)
	writeErr := &types.DownstreamWriteError{Err: io.ErrClosedPipe}
	for _, tc := range []struct {
		name           string
		cause          error
		reason         string
		failedNotice   bool
		lateDisconnect bool
	}{
		{"正常 EOF 缺终态", incomplete, "stream_incomplete", false, false},
		{"失败通知写超时", incomplete, "stream_incomplete", true, false},
		{"通知后客户端断开", incomplete, "stream_incomplete", false, true},
		{"失败通知写超时且断开", incomplete, "stream_incomplete", true, true},
		{"转换失败后断开", conversion, "response_conversion", false, true},
		{"无效事件后断开", errors.Join(codec.ErrResponseConversion, codec.ErrInvalidEvent), "sse_invalid", false, true},
		{"图片未完成后断开", codec.ErrIncompleteResponse, "incomplete_response", false, true},
		{"额度拒绝后通知写超时且断开", quota, "quota", true, true},
		{"客户端主动取消", context.Canceled, "client_cancelled", false, true},
		{"单独下游写失败", writeErr, "downstream_write", false, false},
		{"下游写失败后断开", writeErr, "downstream_write", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := setupLifecycleLogStore(t)
			env := newHealthAttemptEnv(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"})
			a.Context = newAttemptTestContext(ctx)
			a.EnvConfig = config.DefaultEnvConfig()
			a.APIType, a.IsStream = "Messages", true
			a.LogContext = AttemptLogContext{Model: a.RequestedModel, LogStore: metrics.NewChannelLogStore(), RequestLogStore: metrics.NewRequestLogStore(store)}
			id := BindRequestLogID(a.Context)
			state := newRequestLifecycle(a.Context, []byte(`{}`), time.Now())
			state.Stream = true
			a.HandleSuccess = func(c *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, _ string) (*types.Usage, error) {
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				writeProxyTestData(c, http.StatusOK, "text/event-stream", data)
				err = tc.cause
				if tc.failedNotice {
					err = errors.Join(err, &types.DownstreamWriteError{Err: context.DeadlineExceeded})
				}
				if tc.lateDisconnect {
					cancel()
				}
				return nil, fmt.Errorf("delivery: %w", err)
			}
			result := a.TryWithModelMappingFailover()
			require.True(t, result.Handled)
			require.ErrorIs(t, result.LastError, tc.cause)
			if tc.failedNotice {
				require.ErrorIs(t, result.LastError, context.DeadlineExceeded)
			}
			wantStatus, wantHTTP := "failed", http.StatusBadGateway
			wantOutcome, wantHealth := availability.Failure, channelHealthFailure
			switch tc.reason {
			case "downstream_write", "client_cancelled":
				wantStatus, wantHTTP = "cancelled", http.StatusOK
				wantOutcome, wantHealth = availability.Ignored, channelHealthNeutral
			case "quota":
				wantOutcome = availability.Credential
			}
			if tc.lateDisconnect {
				wantHealth = channelHealthNeutral
			}
			require.Equal(t, wantHealth, result.Health)
			require.Equal(t, int32(1), calls.Load())
			require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
			finishRequestLifecycle(a.Context, a.EnvConfig, a.APIType, state)
			require.NoError(t, store.Flush())
			detail, err := store.GetSystemLogDetail(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, wantStatus, detail.Summary.Status)
			require.Equal(t, tc.reason, detail.Summary.ErrorType)
			require.Equal(t, http.StatusOK, detail.Summary.ClientStatusCode)
			require.Equal(t, wantHTTP, detail.Summary.StatusCode)

			logs, _, err := a.LogContext.RequestLogStore.ListPage(t.Context(), logger.RequestLogPageOptions{RequestID: id, ErrorType: tc.reason})
			require.NoError(t, err)
			require.Len(t, logs, 1)
			entry := logs[0]
			require.False(t, entry.Retried)
			require.Equal(t, wantStatus, entry.Status)
			require.Equal(t, tc.reason, entry.ErrorType)
			require.Equal(t, wantHTTP, entry.StatusCode)
			require.Equal(t, http.StatusOK, entry.UpstreamStatusCode)
			require.NotNil(t, entry.Availability)
			require.Equal(t, wantOutcome, entry.Availability.Outcome)
			require.Equal(t, entry.ErrorType, entry.Availability.Reason)
			channel := a.LogContext.LogStore.Get(0)
			require.Len(t, channel, 1)
			require.Equal(t, entry.AttemptID, channel[0].AttemptID)
			require.Equal(t, entry.ErrorType, channel[0].ErrorType)
			stats, err := store.QueryRequestStats(t.Context(), logger.RequestStatsFilter{
				From: state.StartedAt, To: time.Now().UnixMilli(), ErrorType: entry.ErrorType,
			}, time.Minute, nil)
			require.NoError(t, err)
			require.Len(t, stats.Errors, 1)
			require.Equal(t, entry.ErrorType, stats.Errors[0].Name)
			require.Equal(t, int64(1), stats.Errors[0].FailureCount)
		})
	}
}
