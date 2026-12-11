package codec

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMustMarshal(t *testing.T) {
	t.Run("valid values", func(t *testing.T) {
		got := string(MustMarshal(map[string]string{"b": "2", "a": "1"}))
		require.False(t, got != `{"a":"1","b":"2"}`, "MustMarshal = %s, want %s", got, `{"a":"1","b":"2"}`)
		gotSlice := string(MustMarshal([]string{"hello", "世界"}))
		require.False(t, gotSlice != `["hello","世界"]`, "MustMarshal slice = %s", gotSlice)
	})

	t.Run("panics on unserializable input", func(t *testing.T) {
		cases := []struct {
			name string
			val  interface{}
		}{
			{"func", func() {}},
			{"chan", make(chan int)},
			{"NaN", math.NaN()},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer func() {
					r := recover()
					require.Falsef(t, r == nil, "expected panic for %s", tc.name)
					msg, ok := r.(string)
					require.False(t, !ok || !strings.HasPrefix(msg, "codec.MustMarshal: "), "unexpected panic value: %#v", r)
				}()
				_ = MustMarshal(tc.val)
			})
		}
	})
}

func TestMustMarshalIndent(t *testing.T) {
	got := string(MustMarshalIndent(map[string]int{"a": 1}, "", "  "))
	want := "{\n  \"a\": 1\n}"
	require.False(t, got != want, "MustMarshalIndent = %q, want %q", got, want)

	defer func() {
		r := recover()
		require.False(t, r == nil, "expected panic for unserializable input")
		msg, ok := r.(string)
		require.False(t, !ok || !strings.HasPrefix(msg, "codec.MustMarshalIndent: "), "unexpected panic value: %#v", r)
	}()
	_ = MustMarshalIndent(make(chan int), "", "  ")
}

func TestFormatJSONForLog_StableMapKeyOrder(t *testing.T) {
	payload := map[string]interface{}{
		"z_field": 1.0,
		"a_field": "alpha",
		"m_field": true,
		"b_nested": map[string]interface{}{
			"zeta":  3.0,
			"alpha": 1.0,
			"mid":   2.0,
		},
		"content": []interface{}{
			map[string]interface{}{
				"type":    "tool_use",
				"z_extra": "last",
				"a_extra": "first",
				"m_extra": "mid",
				"name":    "bash",
				"id":      "toolu_1",
				"input": map[string]interface{}{
					"z_arg": "z",
					"a_arg": "a",
					"m_arg": "m",
				},
			},
		},
	}

	want := FormatJSONForLog(payload, 200)
	require.True(t, strings.Contains(want, `"input": {"a_arg": "a", "m_arg": "m", "z_arg": "z"}`), "input map keys not sorted deterministically:\n%s", want)

	topA := strings.Index(want, `"a_field":`)
	topB := strings.Index(want, `"b_nested":`)
	topM := strings.Index(want, `"m_field":`)
	topZ := strings.Index(want, `"z_field":`)
	require.False(t, topA <= 0 || topA >= topB || topB >= topM || topM >= topZ, "top-level map keys not sorted deterministically:\n%s", want)

	oneLine := map[string]interface{}{
		"type":    "tool_use",
		"z_extra": "last",
		"a_extra": "first",
		"m_extra": "mid",
		"name":    "bash",
		"id":      "toolu_1",
	}
	wantOneLine := formatMapAsOneLine(oneLine)
	idxA := strings.Index(wantOneLine, `"a_extra": "first"`)
	idxM := strings.Index(wantOneLine, `"m_extra": "mid"`)
	idxZ := strings.Index(wantOneLine, `"z_extra": "last"`)
	require.False(t, idxA <= 0 || idxA >= idxM || idxM >= idxZ, "one-line map extra keys not sorted deterministically:\n%s", wantOneLine)

	// 重复执行多次，验证不受 Go map 随机迭代影响。
	for i := 0; i < 50; i++ {
		if got := FormatJSONForLog(payload, 200); got != want {
			t.Fatalf("iteration %d output drifted:\ngot:\n%s\nwant:\n%s", i, got, want)
		}
		if got := formatMapAsOneLine(oneLine); got != wantOneLine {
			t.Fatalf("iteration %d one-line output drifted:\ngot:\n%s\nwant:\n%s", i, got, wantOneLine)
		}
	}
}

func TestFormatJSONForLog_TruncatesLongFields(t *testing.T) {
	payload := map[string]interface{}{
		"input": []interface{}{
			map[string]interface{}{"role": "user", "content": []interface{}{map[string]interface{}{"type": "input_text", "text": "hi"}}},
			map[string]interface{}{"type": "reasoning", "summary": []interface{}{}, "encrypted_content": strings.Repeat("e", 150)},
			map[string]interface{}{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": strings.Repeat("a", 250)},
		},
		"content": []interface{}{
			map[string]interface{}{"type": "tool_use", "id": "toolu_1", "name": "bash", "input": map[string]interface{}{"command": strings.Repeat("c", 250)}},
		},
	}
	want := "{\n" +
		"  \"content\": [\n" +
		"    {\"type\": \"tool_use\", \"id\": \"toolu_1\", \"input\": {\"command\": \"" + strings.Repeat("c", 197) + "...\"}, \"name\": \"bash\"}\n" +
		"  ],\n" +
		"  \"input\": [\n" +
		"    {\"role\": \"user\", \"content\": [{\"type\": \"input_text\", \"text\": \"hi\"}]},\n" +
		"    {\"type\": \"reasoning\", \"encrypted_content\": \"" + strings.Repeat("e", 97) + "...\", \"summary\": []},\n" +
		"    {\"type\": \"function_call\", \"arguments\": \"" + strings.Repeat("a", 197) + "...\", \"call_id\": \"call_1\", \"name\": \"lookup\"}\n" +
		"  ]\n" +
		"}"
	if got := FormatJSONForLog(payload, 200); got != want {
		t.Fatalf("FormatJSONForLog 输出变化:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestCompactGeminiPart_UsesSharedFunctionFieldRules(t *testing.T) {
	got := compactGeminiPart(map[string]interface{}{
		"text": strings.Repeat("t", 205),
		"functionCall": map[string]interface{}{
			"name": "lookup", "args": map[string]interface{}{"query": strings.Repeat("q", 205)}, "extension": true,
		},
		"functionResponse": map[string]interface{}{
			"name": "lookup", "response": map[string]interface{}{"result": strings.Repeat("r", 205)}, "extension": true,
		},
		"thought": true, "unknown": "discarded",
	})
	require.Equal(t, map[string]interface{}{
		"text":             strings.Repeat("t", 197) + "...",
		"functionCall":     map[string]interface{}{"name": "lookup", "args": map[string]interface{}{"query": strings.Repeat("q", 197) + "..."}},
		"functionResponse": map[string]interface{}{"name": "lookup", "response": map[string]interface{}{"result": strings.Repeat("r", 197) + "..."}},
		"thought":          true,
	}, got)
}

func BenchmarkFormatJSONForLog_MixedItems(b *testing.B) {
	var payload any
	err := json.Unmarshal([]byte(`{"input":[
		{"role":"user","content":[{"type":"input_text","text":"请总结结果"}]},
		{"type":"reasoning","summary":[{"type":"summary_text","text":"working"}]},
		{"type":"function_call","name":"lookup","call_id":"call_1","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"ok"}],
		"content":[{"type":"tool_use","id":"tool_1","name":"lookup","input":{"z":"last","a":"first"}}]}`), &payload)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		FormatJSONForLog(payload, 200)
	}
}
