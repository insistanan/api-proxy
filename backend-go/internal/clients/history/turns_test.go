package history

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestBuildTurns_ClaudeRecords(t *testing.T) {
	const result = `{"type":"user","uuid":"r","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"done"},{"type":"tool_result","tool_use_id":"b","is_error":true,"content":""}]}}`
	const mixed = `{"type":"user","uuid":"m","timestamp":123,"message":{"content":[{"type":"text","text":"问题"},{"type":"tool_result","tool_use_id":"c","content":"ok"},{"type":"image"},{"type":"text","text":"补充"}]}}`
	const anonymous = `{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"},{"type":"text","text":"继续"}]}}`
	const reply = `{"type":"assistant","uuid":"a","message":{"content":"回答"}}`
	for _, tc := range []struct {
		name    string
		records []string
		roles   []string
		ids     []string
		turns   []Turn
	}{
		{
			name: "only results", records: []string{result},
			roles: []string{"tool"}, ids: []string{"r"}, turns: []Turn{},
		},
		{
			name: "mixed and repeated", records: []string{mixed, mixed},
			roles: []string{"tool", "user"}, ids: []string{"m#tool", "m"},
			turns: []Turn{{Index: 1, Title: "问题 补充", Time: 123000}},
		},
		{
			name: "multiple rounds", records: []string{anonymous, reply, result, mixed, anonymous},
			roles: []string{"tool", "user", "assistant", "tool", "tool", "user", "tool", "user"},
			ids:   []string{"message-0", "message-1", "a", "r", "m#tool", "m", "message-6", "message-7"},
			turns: []Turn{{Index: 1, Title: "继续"}, {Index: 5, Title: "问题 补充", Time: 123000}, {Index: 7, Title: "继续"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			collector := newMessageCollector("claude", 0)
			for _, record := range tc.records {
				if err := collector.add(gjson.Parse(record)); err != nil {
					t.Fatal(err)
				}
			}
			if len(collector.messages) != len(tc.roles) {
				t.Fatalf("messages = %+v", collector.messages)
			}
			for i, message := range collector.messages {
				if message.Role != tc.roles[i] || message.ID != tc.ids[i] {
					t.Fatalf("message %d = %+v", i, message)
				}
				for _, block := range message.Blocks {
					if (message.Role == "tool") != (block.Kind == "tool_result") {
						t.Fatalf("unexpected block in %+v", message)
					}
				}
				if message.ID == "r" && (len(message.Blocks) != 2 || message.Blocks[0].CallID != "a" || !message.Blocks[1].Error) {
					t.Fatalf("lost tool results: %+v", message.Blocks)
				}
				if message.ID == "m" && (len(message.Blocks) != 3 || message.Blocks[1].Kind != "image") {
					t.Fatalf("lost image: %+v", message.Blocks)
				}
			}
			if turns := buildTurns(collector.messages); !reflect.DeepEqual(turns, tc.turns) {
				t.Fatalf("turns = %+v, want %+v", turns, tc.turns)
			}
		})
	}
}

func TestBuildTurns_UserContent(t *testing.T) {
	text := func(value string) Block { return Block{Kind: "text", Text: value} }
	image := Block{Kind: "image"}
	for _, tc := range []struct {
		name   string
		blocks []Block
		title  string
	}{
		{"empty", nil, ""},
		{"whitespace", []Block{text(" \t\n")}, ""},
		{"injected", []Block{text(" <system-reminder>说明"), text("<environment_context>"), text("# AGENTS.md instructions"), text("<permissions instructions>")}, ""},
		{"injected and text", []Block{text("<system-reminder>说明"), text(" 正文\n内容 "), image}, "正文 内容"},
		{"image", []Block{image}, "[图片]"},
		{"images", []Block{image, text(" "), image}, "[图片 ×2]"},
		{"other blocks", []Block{{Kind: "notice"}, {Kind: "tool_result", Text: "ok"}}, ""},
		{"long title", []Block{text(strings.Repeat("字", 101))}, strings.Repeat("字", 100) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildTurns([]Message{
				{Role: "system", Blocks: []Block{text("说明")}},
				{Role: "user", Blocks: tc.blocks, Time: 42},
			})
			want := []Turn{}
			if tc.title != "" {
				want = append(want, Turn{Index: 1, Title: tc.title, Time: 42})
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("turns = %+v, want %+v", got, want)
			}
		})
	}
}
