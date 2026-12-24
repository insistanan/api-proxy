package togemini

import (
	"encoding/json"
	"testing"

	"insistanan/api-proxy/internal/protocol/types"

	"github.com/stretchr/testify/require"
)

const finalMessage = `{"type":"message","content":[{"type":"output_text","text":"answer"}]}`
const finalThought = `{"type":"reasoning","summary":[{"type":"summary_text","text":"thought"}]}`
const finalCall = `{"type":"function_call","id":"fc_call","call_id":"call","name":"search","arguments":"{\"query\":\"test\"}"}`
const completedResponse = `{"type":"response.completed","response":{"status":"completed","output":[` + finalMessage + `,` + finalThought + `,` + finalCall + `]}}`

func TestResponsesStream_FinalOutputAndDeltaDeduplication(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		stream, err := NewStream("responses")
		require.NoError(t, err)
		var parts []types.GeminiPart
		feed := func(event string) {
			chunks, err := stream.Feed([]byte(event))
			require.NoError(t, err)
			for _, chunk := range chunks {
				for _, candidate := range chunk.Candidates {
					if candidate.Content != nil {
						parts = append(parts, candidate.Content.Parts...)
					}
				}
			}
		}
		if streamed {
			feed(`{"type":"response.output_text.delta","delta":"answer"}`)
			feed(`{"type":"response.reasoning_summary_text.delta","delta":"thought"}`)
			feed(`{"type":"response.output_item.done","item":` + finalCall + `}`)
			feed(`{"type":"response.output_item.done","item":` + finalCall + `}`)
		}
		feed(completedResponse)
		require.Len(t, parts, 3)
		require.Equal(t, "answer", parts[0].Text)
		require.Equal(t, "thought", parts[1].Text)
		require.True(t, parts[1].Thought)
		require.Equal(t, "search", parts[2].FunctionCall.Name)
		arguments, err := json.Marshal(parts[2].FunctionCall.Args)
		require.NoError(t, err)
		require.JSONEq(t, `{"query":"test"}`, string(arguments))
		final, err := stream.Final()
		require.NoError(t, err)
		require.Equal(t, "STOP", final.Candidates[0].FinishReason)
	}
}

func TestResponsesStream_TerminalReasons(t *testing.T) {
	for _, tc := range []struct {
		event, delta, reason string
	}{
		{`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`, "", "MAX_TOKENS"},
		{`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"denied"}]}]}}`, "", "SAFETY"},
		{`{"type":"response.completed","response":{"status":"completed","output":[]}}`, `{"type":"response.refusal.delta","delta":"denied"}`, "SAFETY"},
	} {
		stream, err := NewStream("responses")
		require.NoError(t, err)
		if tc.delta != "" {
			_, err = stream.Feed([]byte(tc.delta))
			require.NoError(t, err)
		}
		_, err = stream.Feed([]byte(tc.event))
		require.NoError(t, err)
		final, err := stream.Final()
		require.NoError(t, err)
		require.Equal(t, tc.reason, final.Candidates[0].FinishReason)
	}
}

func BenchmarkResponsesToGeminiStream(b *testing.B) {
	events := [][]byte{
		[]byte(`{"type":"response.output_text.delta","delta":"answer"}`),
		[]byte(`{"type":"response.reasoning_text.delta","delta":"thought"}`),
		[]byte(`{"type":"response.output_item.done","item":` + finalCall + `}`),
		[]byte(completedResponse),
	}
	b.ReportAllocs()
	for b.Loop() {
		stream, err := NewStream("responses")
		if err != nil {
			b.Fatal(err)
		}
		for _, event := range events {
			if _, err := stream.Feed(event); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := stream.Final(); err != nil {
			b.Fatal(err)
		}
	}
}
