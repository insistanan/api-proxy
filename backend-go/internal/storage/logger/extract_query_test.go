package logger

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/availability"
)

func TestExtractQuery_PreservesAgentIdentityAndJoinsModelObservations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	at := time.Now().UnixMilli()
	start, err := json.Marshal(RequestLifecycle{StartedAt: at, AgentID: "agent", ParentAgentID: "parent", ConversationID: "session", PromptPreview: "日志标题"})
	require.NoError(t, err)
	end, err := json.Marshal(RequestLifecycle{StartedAt: at, EndedAt: at + 100, ConversationID: "session", Status: "success", PromptPreview: "日志标题"})
	require.NoError(t, err)
	for _, entry := range []TrafficLog{
		{RequestID: "r", Phase: PhaseRequestStart, APIType: "chat", UnixMilli: at, Body: string(start)},
		{RequestID: "r", Phase: PhaseClientRequest, APIType: "chat", UnixMilli: at + 1, Body: `{"messages":[{"role":"user","content":"原文"}]}`},
		{RequestID: "r", Phase: PhaseRequestEnd, APIType: "chat", UnixMilli: at + 100, Body: string(end)},
	} {
		require.NoError(t, store.RecordTraffic(entry))
	}
	require.NoError(t, store.RecordRequest(RequestLogRecord{RequestID: "r", APIType: "chat", UnixMilli: at + 100,
		Payload:      []byte(`{"requestId":"r","model":"alias","resolvedModel":"gpt-5","channelName":"渠道","success":true}`),
		Availability: &availability.Sample{Kind: "chat", ChannelID: "channel", Model: "gpt-5", Outcome: availability.Success},
	}))
	require.NoError(t, store.Flush())
	ctx := context.Background()
	rows, err := store.QueryExtractRequests(ctx, 0, "", 200)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "agent", rows[0].Summary.AgentID)
	require.Equal(t, "parent", rows[0].Summary.ParentAgentID)
	require.Equal(t, "日志标题", rows[0].Title)
	input, err := store.QueryExtractInput(ctx, "r")
	require.NoError(t, err)
	require.NotNil(t, input)
	require.Contains(t, input.Body, "原文")
	models, err := store.QueryExtractModels(ctx, "r")
	require.NoError(t, err)
	require.Equal(t, []ExtractModelObservation{{Kind: "chat", ChannelID: "channel", ChannelName: "渠道", ResolvedModel: "gpt-5", RequestedModel: "alias", Success: true}}, models)
}

func TestExtractQuery_ReplyPrefersAvailableCompleteUpstream(t *testing.T) {
	for _, test := range []struct {
		name, upstream string
		truncated      bool
		wantPhase      string
	}{
		{"complete_upstream", `{"content":[]}`, false, PhaseUpstreamResponse},
		{"missing_upstream_body", "", false, PhaseStreamSynth},
		{"legacy_omitted_sse", `[omitted image; media_type={"choices":[{"index":0; bytes=33]`, false, PhaseStreamSynth},
		{"truncated_upstream", `{"content":[`, true, PhaseStreamSynth},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			for _, entry := range []TrafficLog{
				{RequestID: "r", Phase: PhaseStreamSynth, Body: "旧合成日志"},
				{RequestID: "r", Phase: PhaseUpstreamResponse, StatusCode: 200, Body: test.upstream, Truncated: test.truncated},
				{RequestID: "r", Phase: PhaseStreamSynth, Body: "完整回复"},
				{RequestID: "r", Phase: PhaseUpstreamResponse, StatusCode: 500, Body: `{"error":"不能用失败响应补全"}`},
			} {
				require.NoError(t, store.RecordTraffic(entry))
			}
			require.NoError(t, store.Flush())
			reply, err := store.QueryExtractReply(context.Background(), "r")
			require.NoError(t, err)
			require.NotNil(t, reply)
			require.Equal(t, test.wantPhase, reply.Phase)
			require.False(t, reply.Truncated)
			if reply.Phase == PhaseStreamSynth {
				require.Equal(t, "完整回复", reply.Body, "不能返回旧合成日志")
			}
		})
	}
}

func TestSystemSummary_AgentIdentityFallsBackToEndLifecycle(t *testing.T) {
	for _, rows := range [][]trafficRowMeta{
		{{Phase: PhaseRequestStart, Lifecycle: &RequestLifecycle{AgentID: "agent", ParentAgentID: "parent"}}, {Phase: PhaseRequestEnd, Lifecycle: &RequestLifecycle{}}},
		{{Phase: PhaseRequestStart, Lifecycle: &RequestLifecycle{}}, {Phase: PhaseRequestEnd, Lifecycle: &RequestLifecycle{AgentID: "agent", ParentAgentID: "parent"}}},
	} {
		summary := buildSystemLogSummary("r", rows, nil)
		require.Equal(t, "agent", summary.AgentID)
		require.Equal(t, "parent", summary.ParentAgentID)
	}
}
