package respitems

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestHistoryDedupPreservesBusinessDifferences(t *testing.T) {
	for _, pair := range [][2]string{
		{`{"type":"function_call","call_id":"a","arguments":"{\"annotations\":1}"}`, `{"type":"function_call","call_id":"a","arguments":"{\"annotations\":2}"}`},
		{`{"type":"file_search_call","queries":["a"]}`, `{"type":"file_search_call","queries":["b"]}`},
		{`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a","annotations":[1]}]}`, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a","annotations":[2]}]}`},
		{`{"type":"future_tool","input":{"id":9007199254740993}}`, `{"type":"future_tool","input":{"id":9007199254740992}}`},
	} {
		var left, right types.ResponsesItem
		require.NoError(t, json.Unmarshal([]byte(pair[0]), &left))
		require.NoError(t, json.Unmarshal([]byte(pair[1]), &right))
		_, matched := ResponsesItemsPrefixMatch([]types.ResponsesItem{left}, []types.ResponsesItem{right})
		require.False(t, matched)
		_, rawMatched := ResponsesItemsPrefixMatchRaw([]types.ResponsesItem{left}, []json.RawMessage{json.RawMessage(pair[1])})
		require.False(t, rawMatched)
	}
}

func TestHistoryDedupDoesNotSkipExplicitReasoning(t *testing.T) {
	history := []types.ResponsesItem{{Type: "reasoning", EncryptedContent: "one"}, {Type: "message", Role: "assistant", Content: "answer"}}
	_, matched := ResponsesItemsPrefixMatch(history, history[1:])
	require.True(t, matched)
	current := append([]types.ResponsesItem(nil), history...)
	current[0].EncryptedContent = "two"
	_, matched = ResponsesItemsPrefixMatch(history, current)
	require.False(t, matched)
}

func TestHistoryDedup_RequiresStableIdentityForSuffix(t *testing.T) {
	for _, stableID := range []bool{false, true} {
		t.Run(map[bool]string{false: "无稳定身份", true: "有稳定身份"}[stableID], func(t *testing.T) {
			replayed := types.ResponsesItem{Type: "message", Role: "assistant", Content: "answer"}
			if stableID {
				replayed.ID = "msg_answer"
			}
			history := []types.ResponsesItem{
				{Type: "message", Role: "user", Content: "older"},
				{Type: "reasoning", EncryptedContent: "opaque"},
				replayed,
				{Type: "message", Role: "user", Content: "follow up"},
			}
			current := append([]types.ResponsesItem(nil), history[2:]...)
			current = append(current, types.ResponsesItem{Type: "message", Role: "assistant", Content: "new answer"})
			end, matched := ResponsesItemsPrefixMatch(history, current)
			require.Equal(t, stableID, matched)
			if stableID {
				require.Equal(t, 2, end)
			}
			merged := MergeResponsesItemsDedup(history, current)
			if stableID {
				require.Len(t, merged, len(history)+1)
			} else {
				require.Len(t, merged, len(history)+len(current))
			}
		})
	}
}

func TestHistoryDedup_MatchesCompleteSuffixWithOptionalReasoning(t *testing.T) {
	user := types.ResponsesItem{Type: "message", Role: "user", Content: "question"}
	answer := types.ResponsesItem{Type: "message", ID: "answer", Role: "assistant", Content: "answer"}
	reasoning := types.ResponsesItem{Type: "reasoning", EncryptedContent: "opaque"}
	otherReasoning := types.ResponsesItem{Type: "reasoning", EncryptedContent: "different"}
	next := types.ResponsesItem{Type: "message", Role: "user", Content: "next"}
	for _, tc := range []struct {
		name    string
		history []types.ResponsesItem
		current []types.ResponsesItem
		overlap int
		matched bool
	}{
		{
			name:    "完整重放省略多条推理",
			history: []types.ResponsesItem{reasoning, user, reasoning, answer, reasoning},
			current: []types.ResponsesItem{user, answer, next},
			overlap: 2,
			matched: true,
		},
		{
			name:    "稳定后缀前后都有推理",
			history: []types.ResponsesItem{user, reasoning, answer, reasoning},
			current: []types.ResponsesItem{answer, next},
			overlap: 1,
			matched: true,
		},
		{
			name:    "显式推理计入输入条数",
			history: []types.ResponsesItem{reasoning, user, answer},
			current: []types.ResponsesItem{reasoning, user, answer, next},
			overlap: 3,
			matched: true,
		},
		{
			name:    "不同的显式推理不能省略",
			history: []types.ResponsesItem{reasoning, user},
			current: []types.ResponsesItem{otherReasoning, user},
		},
		{
			name:    "相同身份也不能跳过后续正文",
			history: []types.ResponsesItem{user, answer, next},
			current: []types.ResponsesItem{answer},
		},
		{
			name:    "仅推理不能证明重放",
			history: []types.ResponsesItem{reasoning, reasoning},
			current: []types.ResponsesItem{reasoning, reasoning},
		},
		{
			name:    "省略开头推理仍是完整重放",
			history: []types.ResponsesItem{reasoning, user},
			current: []types.ResponsesItem{user},
			overlap: 1,
			matched: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end, matched := ResponsesItemsPrefixMatch(tc.history, tc.current)
			require.Equal(t, tc.matched, matched)
			require.Equal(t, tc.overlap, end)
			merged := MergeResponsesItemsDedup(tc.history, tc.current)
			require.Len(t, merged, len(tc.history)+len(tc.current)-tc.overlap)
			require.Equal(t, tc.history, merged[:len(tc.history)])
		})
	}
}

func BenchmarkResponsesPrefixMatch_NewMessage(b *testing.B) {
	history := make([]types.ResponsesItem, 256)
	for i := range history {
		history[i] = types.ResponsesItem{Type: "message", Role: "user", Content: strings.Repeat("历史内容 ", 128)}
	}
	current := []types.ResponsesItem{{Type: "message", Role: "user", Content: strings.Repeat("本轮新增内容 ", 128)}}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, matched := ResponsesItemsPrefixMatch(history, current); matched {
			b.Fatal("新增消息不应匹配历史")
		}
	}
}

func TestResponsesCompaction_BorrowedInputMatchesDecodedInput(t *testing.T) {
	for _, source := range []string{
		`"text"`, `[]`, `[{"type":"message","content":"text"}]`,
		`[{"type":"message"},{"type":"compaction","encrypted_content":"opaque"}]`,
		`[{"type":"compaction_summary","encrypted_content":"opaque"}]`,
		`[{"type":"future_tool","payload":{"type":"compaction"}}]`,
	} {
		var input any
		require.NoError(t, json.Unmarshal([]byte(source), &input))
		require.Equal(t, ResponsesItemsContainCompactionFromInput(input), ResponsesItemsContainCompactionFromInput(json.RawMessage(source)), source)
	}
}
