package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/storage/logger"
)

func TestInsightsModelSelection_KeepsWinningSampleEntryProtocol(t *testing.T) {
	_, manager, _ := insightsTextTestEnv(t)
	logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logs.Close()) })
	selectModel := newInsightsModelSelector(logs, manager)
	_, err = selectModel(context.Background())
	require.ErrorContains(t, err, "暂无有效可用率样本")
	for _, tc := range []struct {
		kind                string
		successes, failures int
		excluded, suspended bool
	}{
		{kind: "messages", successes: 1, failures: 1},
		{kind: "responses", successes: 3},
		{kind: "chat", successes: 5, excluded: true},
		{kind: "gemini", successes: 5, suspended: true},
	} {
		upstream := config.UpstreamConfig{
			UpstreamIdentity:     config.UpstreamIdentity{ID: tc.kind, Name: tc.kind, BaseURL: "https://example.test/" + tc.kind, ServiceType: "openai", APIKeys: []string{"test"}},
			UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "other-model"},
		}
		upstream.ExcludeFromConversation = tc.excluded
		if tc.suspended {
			upstream.Status = config.ChannelStatusSuspended
		}
		_, err := manager.AddChannel(tc.kind, upstream)
		require.NoError(t, err)
		upstreams, _, err := manager.GetChannelConfig(tc.kind)
		require.NoError(t, err)
		require.Len(t, upstreams, 1)
		candidateID := upstreams[0].RequestIdentity("test").Fingerprint()
		for i := range tc.successes + tc.failures {
			outcome := availability.Success
			if i >= tc.successes {
				outcome = availability.Failure
			}
			requestID := fmt.Sprintf("%s-%d", tc.kind, i)
			require.NoError(t, logs.RecordRequest(logger.RequestLogRecord{
				RequestID: requestID, APIType: tc.kind, UnixMilli: time.Now().Add(-time.Second).UnixMilli(), Payload: []byte(`{}`),
				Availability: &availability.Sample{Kind: tc.kind, ChannelID: tc.kind, Model: "grok-4.7", CandidateID: candidateID, Outcome: outcome},
			}))
		}
	}
	require.NoError(t, logs.Flush())
	selected, err := selectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, insights.ModelSelection{Model: "grok-4.7", Kind: "responses"}, selected, "保留入口池，不能用上游 ServiceType 或模型家族代替")
}
