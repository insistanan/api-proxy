package upstreamreq

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAntigravityIdentity_PreserveInstructionsAndHistory(t *testing.T) {
	for _, tc := range []struct {
		format, body, prefix, rules, user string
	}{
		{BodyFormatMessages, `{"system":[{"type":"text","text":"You are an AI agent running in OpenCode, a coding agent harness.\nKeep tools.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"You are Codex, an agent based on GPT-6."}]}`,
			"system.0.text", "system.1.text", "messages.0.content"},
		{BodyFormatResponses, `{"instructions":"You are opencode, an agent for coding.\nKeep tools.","input":"You are Codex, an agent based on GPT-6."}`,
			"instructions", "instructions", "input"},
		{BodyFormatChat, `{"messages":[{"role":"developer","content":[{"type":"text","text":"You are an AI agent running in OpenCode.\nKeep tools."}]},{"role":"user","content":"You are Codex, an agent based on GPT-6."}]}`,
			"messages.0.content", "messages.1.content.0.text", "messages.2.content"},
		{BodyFormatGemini, `{"systemInstruction":{"parts":[{"text":"You are an AI agent running in OpenCode.\nKeep tools."}]},"contents":[{"role":"user","parts":[{"text":"You are Codex, an agent based on GPT-6."}]}]}`,
			"systemInstruction.parts.0.text", "systemInstruction.parts.1.text", "contents.0.parts.0.text"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			req := &http.Request{Header: http.Header{"User-Agent": {"test-client"}}}
			body, err := ApplyDisguisedIdentity(req, []byte(tc.body), IdentityKindAntigravity, tc.format, true)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(req.UserAgent(), "antigravity/cli/"))
			require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
			require.True(t, strings.HasPrefix(gjson.GetBytes(body, tc.prefix).String(), "<identity>\nYou are Antigravity,"))
			require.True(t, strings.HasSuffix(gjson.GetBytes(body, tc.rules).String(), "You are an AI agent.\nKeep tools."))
			require.Equal(t, "You are Codex, an agent based on GPT-6.", gjson.GetBytes(body, tc.user).String())
			if tc.format == BodyFormatMessages {
				require.Equal(t, "ephemeral", gjson.GetBytes(body, "system.1.cache_control.type").String())
			}
			repeated, err := ApplyDisguisedIdentity(req, body, IdentityKindAntigravity, tc.format, true)
			require.NoError(t, err)
			require.Equal(t, body, repeated)
		})
	}
}

func TestAntigravityIdentity_OnlyRewriteLeadingDeclarations(t *testing.T) {
	previous := identityOpeners()
	t.Cleanup(func() {
		customIdentityMu.Lock()
		activeIdentityOpeners = previous
		customIdentityMu.Unlock()
	})
	require.NoError(t, SetCustomIdentityPatterns([]string{`^`, `Example Agent\.`, `^Custom Agent`, `^You are Cursor, keep tool output intact\.`}))
	const instructions = "\n# Tools\nKeep tools.\nInstructions from: AGENTS.md\nRFC 2119: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL."
	for _, tc := range []struct{ input, want string }{
		{"You are an AI agent running in OpenCode, a coding agent harness." + instructions, "You are an AI agent." + instructions},
		{"You are an AI agent running in OpenCode, use only declared tools.", "You are an AI agent, use only declared tools."},
		{"You are OpenCode, an agent for coding. Keep tools.", "You are an AI agent. Keep tools."},
		{"You are OpenCodeX, an agent for coding.", "You are OpenCodeX, an agent for coding."},
		{"You are Cursor, keep tool output intact.", "You are an AI agent, keep tool output intact."},
		{"You are WorkBuddy, use only local tools.", "You are an AI agent, use only local tools."},
		{"You are an AI agent running in OpenCode, a coding agent harness. Help users with their tasks.", "You are an AI agent. Help users with their tasks."},
		{"x-anthropic-billing-header: test\r\nExample Agent." + instructions, "You are an AI agent." + instructions},
		{"Preserve this. Example Agent." + instructions, "Preserve this. Example Agent." + instructions},
		{"Custom AgentX" + instructions, "Custom AgentX" + instructions},
		{"Custom Agent, keep tools.", "You are an AI agent, keep tools."},
		{"Custom Agent", "You are an AI agent."},
		{"<identity>You are Antigravity, incomplete.", "<identity>You are Antigravity, incomplete."},
		{"Quote: You are Antigravity, ...", "Quote: You are Antigravity, ..."},
		{"<identity>Example: You are Antigravity, ...</identity>", "<identity>Example: You are Antigravity, ...</identity>"},
	} {
		r := newAntigravityRewrite(antigravityDisguiseVersion())
		require.Equal(t, tc.want, r.systemText(tc.input))
		require.False(t, r.hasIdentity)
	}
}

func TestAntigravityIdentity_RefreshOnlyOneIdentity(t *testing.T) {
	body := []byte(`{"system":[{"type":"text","text":"<identity>\nYou are Antigravity, old.\n</identity>\n<identity>You are Antigravity, adjacent.</identity>\nKeep A"},{"type":"text","text":"<identity>You are Antigravity, duplicate.</identity>\nKeep B"}]}`)
	result, err := ApplyDisguisedIdentity(&http.Request{Header: make(http.Header)}, body, IdentityKindAntigravity, BodyFormatMessages, false)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(result), "<identity>"))
	require.Equal(t, antigravityPromptText(antigravityDisguiseVersion())+"\nKeep A", gjson.GetBytes(result, "system.0.text").String())
	require.Equal(t, "\nKeep B", gjson.GetBytes(result, "system.1.text").String())
}

func TestAntigravityIdentity_GeminiKeepsRawHistoryAndSystemFieldName(t *testing.T) {
	const history = `[{ "role":"model", "parts":[{"text":"You are OpenCode.","thoughtSignature":"original"}] }]`
	body := []byte(`{"system_instruction":{"parts":[{"text":"You are OpenCode. Keep rules."}]},"contents":` + history + `,"seed":9007199254740993}`)
	result, err := ApplyDisguisedIdentity(&http.Request{Header: make(http.Header)}, body, IdentityKindAntigravity, BodyFormatGemini, false)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(result, "systemInstruction").Exists())
	require.Contains(t, gjson.GetBytes(result, "system_instruction.parts.0.text").String(), "<identity>")
	require.Equal(t, "You are an AI agent. Keep rules.", gjson.GetBytes(result, "system_instruction.parts.1.text").String())
	require.Equal(t, history, gjson.GetBytes(result, "contents").Raw)
	require.Equal(t, "9007199254740993", gjson.GetBytes(result, "seed").Raw)
}

func TestAntigravityIdentity_GeminiEmptyCacheStillInjects(t *testing.T) {
	for _, body := range []string{
		`{"cachedContent":null,"systemInstruction":null}`,
		`{"cached_content":"","system_instruction":null}`,
	} {
		rewrite := newAntigravityRewrite(antigravityDisguiseVersion())
		result, err := rewrite.body([]byte(body), BodyFormatGemini)
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(string(result), "<identity>"))
	}
}

func TestAntigravityIdentity_InvalidPayloads(t *testing.T) {
	for _, tc := range []struct{ format, input string }{
		{BodyFormatResponses, `{`},
		{BodyFormatResponses, `{"instructions":{"text":"keep"}}`},
		{BodyFormatResponses, `{"instructions":"first","instructions":"second"}`},
		{BodyFormatMessages, `{"system":123}`},
		{BodyFormatMessages, `{"system":[{"type":"text","text":123}]}`},
		{BodyFormatChat, `{"messages":"keep"}`},
		{BodyFormatChat, `{"messages":[{"role":"system","content":{"text":"keep"}}]}`},
		{BodyFormatChat, `{"messages":[{"role":"developer","content":[{"type":"text","text":false}]}]}`},
		{BodyFormatGemini, `{"systemInstruction":{"parts":"keep"}}`},
		{BodyFormatGemini, `{"systemInstruction":{"parts":["keep"]}}`},
		{BodyFormatGemini, `{"systemInstruction":{},"system_instruction":{}}`},
		{BodyFormatGemini, `{"systemInstruction":null,"system_instruction":{}}`},
		{BodyFormatGemini, `{"cached_content":true}`},
		{BodyFormatGemini, `{"cachedContent":"","cached_content":null}`},
		{BodyFormatGemini, `{"cachedContent":null,"cachedContent":"cachedContents/a"}`},
		{BodyFormatGemini, `{"cachedContent":"cachedContents/a","cached_content":"cachedContents/b"}`},
	} {
		req := &http.Request{Header: http.Header{"User-Agent": {"test-client"}}}
		out, err := ApplyDisguisedIdentity(req, []byte(tc.input), IdentityKindAntigravity, tc.format, false)
		require.Error(t, err)
		require.Nil(t, out)
		require.Equal(t, "test-client", req.UserAgent())
		require.Zero(t, AntigravityVersionFromContext(req.Context()))
	}
}
