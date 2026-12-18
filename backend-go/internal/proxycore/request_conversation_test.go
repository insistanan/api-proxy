package proxycore

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

func TestConversationBranchesUseStableClientIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		headers map[string]string
		body    string
		thread  string
		branch  string
		agent   string
	}{
		{name: "通用线程请求头", headers: map[string]string{"Thread-Id": "thread-a"}, body: `{}`, thread: "thread-a"},
		{name: "通用 X 请求头", headers: map[string]string{"X-Thread-Id": "thread-a", "X-Branch-Id": "branch-a", "X-Agent-Id": "agent-a"}, body: `{}`, thread: "thread-a", branch: "branch-a", agent: "agent-a"},
		{name: "下划线请求头", headers: map[string]string{"Thread_id": "thread-a", "Branch_id": "branch-a", "Agent_id": "agent-a"}, body: `{}`, thread: "thread-a", branch: "branch-a", agent: "agent-a"},
		{name: "根字段 snake_case", body: `{"thread_id":"thread-a","branch_id":"branch-a","agent_id":"agent-a"}`, thread: "thread-a", branch: "branch-a", agent: "agent-a"},
		{name: "metadata camelCase", body: `{"metadata":{"threadId":"thread-a","branchId":"branch-a","agentId":"agent-a"}}`, thread: "thread-a", branch: "branch-a", agent: "agent-a"},
		{name: "结构化 user_id", body: `{"metadata":{"user_id":"{\"thread_id\":\"thread-a\",\"branch_id\":\"branch-a\",\"agent_id\":\"agent-a\"}"}}`, thread: "thread-a", branch: "branch-a", agent: "agent-a"},
		{name: "Cursor agent", headers: map[string]string{"X-Cursor-Agent-Id": "agent-a"}, body: `{}`, agent: "agent-a"},
		{name: "Codex 根会话不遮蔽线程元数据", headers: map[string]string{"X-Codex-Turn-Metadata": `{"thread_id":"side","session_id":"side","forked_from_thread_id":"root","turn_id":"turn-a"}`}, body: `{}`, thread: "side"},
		{name: "请求头优先于元数据", headers: map[string]string{"Thread-Id": "header", "X-Codex-Turn-Metadata": `{"thread_id":"metadata"}`}, body: `{"thread_id":"body"}`, thread: "header"},
		{name: "临时身份和父节点不能构成分支", headers: map[string]string{"X-Client-Request-Id": "request-a", "X-Codex-Turn-Metadata": `{"turn_id":"turn-a","root_turn_id":"root-turn","parent_thread_id":"parent","forked_from_thread_id":"parent","agent_name":"/root"}`}, body: `{"previous_response_id":"response-a","prompt_cache_key":"cache-a","parent_thread_id":"parent","parent_agent_id":"parent-agent","run_id":"run-a"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := createProxyTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			ctx.Request.Header.Set("Session-Id", "root")
			for name, value := range test.headers {
				ctx.Request.Header.Set(name, value)
			}
			identity := mustResolveIdentity(t, ctx, []byte(test.body))
			// Cursor 仍沿用既有的 session 匹配范围规则。
			require.False(t, identity.ClientFamily != "cursor" && (identity.ExplicitID != "root" || identity.Source != "session_header"), "分支身份改变了已有会话归组: %+v", identity)
			require.False(t, identity.ThreadID != test.thread || identity.BranchID != test.branch || identity.AgentID != test.agent, "分支身份提取错误: %+v", identity)
			wantKey := conversationBranchKey(conversation.Identity{ThreadID: test.thread, BranchID: test.branch, AgentID: test.agent})
			require.False(t, conversationBranchKey(identity) != wantKey, "分支键包含了无关请求字段")
		})
	}
}

func TestConversationBranchKeysDoNotCollideAcrossDimensions(t *testing.T) {
	seen := make(map[string]bool)
	for _, identity := range []conversation.Identity{
		{ThreadID: "same"}, {BranchID: "same"}, {AgentID: "same"},
		{ThreadID: "a:b", BranchID: "c"}, {ThreadID: "a", BranchID: "b:c"},
	} {
		key := conversationBranchKey(identity)
		require.False(t, key == "" || seen[key], "不同分支身份发生碰撞: %+v", identity)
		seen[key] = true
	}
}

func TestGenericThreadHeaderProvidesIdentityWithoutSession(t *testing.T) {
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	ctx.Request.Header.Set("Thread-Id", "standalone-thread")
	identity := mustResolveIdentity(t, ctx, []byte(`{}`))
	require.False(t, identity.ExplicitID != "standalone-thread" || identity.Source != "thread_header", "单独线程标识未形成稳定会话: %+v", identity)
}

func TestExtractConversationID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		header string
		body   string
		want   string
	}{
		{
			name: "structured Claude Code metadata user ID",
			body: `{"metadata":{"user_id":"{\"session_id\":\"claude-session\"}"}}`,
			want: "claude-session",
		},
		{
			name: "ordinary user ID is not a conversation",
			body: `{"metadata":{"user_id":"user-123"}}`,
			want: "",
		},
		{
			name:   "Codex turn metadata thread ID",
			header: `{"session_id":"installation-123","thread_id":"thread-123"}`,
			body:   `{}`,
			want:   "thread-123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, _ := createProxyTestContext(httptest.NewRecorder())
			request := httptest.NewRequest("POST", "/v1/responses", nil)
			if tt.header != "" {
				request.Header.Set("X-Codex-Turn-Metadata", tt.header)
			}
			ctx.Request = request
			identity, err := ResolveConversationIdentity(ctx, []byte(tt.body))
			require.NoError(t, err)
			require.False(t, identity.ExplicitID != tt.want, "ExplicitID = %q, want %q", identity.ExplicitID, tt.want)
		})
	}
}

func mustResolveIdentity(t *testing.T, ctx *ProxyContext, body []byte) conversation.Identity {
	t.Helper()
	identity, err := ResolveConversationIdentity(ctx, body)
	require.NoError(t, err)
	return identity
}

func TestResolveConversationIdentityRejectsInvalidJSON(t *testing.T) {
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ctx.Request.Header.Set("Thread-Id", "thread-a")
	if _, err := ResolveConversationIdentity(ctx, []byte(`{bad`)); err == nil {
		t.Fatal("非法 JSON 必须返回错误，不能只靠请求头继续解析身份")
	}
}

func TestResolveConversationIdentitySeparatesCursorRootAndAgent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	request := httptest.NewRequest("POST", "/v1/messages", nil)
	request.Header.Set("User-Agent", "cursor/1.0")
	request.Header.Set("X-Cursor-Composer-Id", "composer-1")
	request.Header.Set("X-Cursor-Agent-Id", "agent-2")
	request.Header.Set("X-Cursor-Parent-Agent-Id", "agent-1")
	ctx.Request = request

	identity := mustResolveIdentity(t, ctx, []byte(`{"messages":[],"prompt_cache_key":"cache-scope"}`))
	require.False(t, identity.ClientFamily != "cursor" || identity.ExplicitID != "composer-1" || identity.AgentID != "agent-2" || identity.ParentAgentID != "agent-1", "unexpected identity: %#v", identity)
	require.False(t, identity.ScopeID != "cache-scope", "scope ID = %q", identity.ScopeID)
}

func TestPromptCacheKeyIsScopeNotExplicitConversation(t *testing.T) {
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	identity := mustResolveIdentity(t, ctx, []byte(`{"prompt_cache_key":"shared-cache","messages":[]}`))
	require.False(t, identity.ExplicitID != "", "prompt cache key became explicit conversation ID: %#v", identity)
	require.False(t, identity.ScopeID != "shared-cache", "scope ID = %q", identity.ScopeID)
}

func TestCursorSessionIDIsOnlyAMatchingScope(t *testing.T) {
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	request := httptest.NewRequest("POST", "/v1/messages", nil)
	request.Header.Set("User-Agent", "cursor/1.0")
	request.Header.Set("Session-Id", "cursor-window-session")
	ctx.Request = request
	identity := mustResolveIdentity(t, ctx, []byte(`{"messages":[]}`))
	require.False(t, identity.ExplicitID != "", "Cursor session ID became an explicit conversation: %#v", identity)
	require.False(t, identity.ScopeID != "cursor-window-session", "scope ID = %q", identity.ScopeID)
}

func TestCursorMasqueradingAsClaudeCodeDoesNotMergeBySessionHeader(t *testing.T) {
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	request := httptest.NewRequest("POST", "/v1/messages", nil)
	request.Header.Set("X-Claude-Code-Session-Id", "shared-editor-session")
	ctx.Request = request
	identity := mustResolveIdentity(t, ctx, []byte(`{"messages":[{"role":"user","content":"<user_info>cursor</user_info><user_query>hello</user_query>"}]}`))
	require.False(t, identity.ClientFamily != "cursor" || identity.ExplicitID != "" || identity.ScopeID != "shared-editor-session", "unexpected masquerading Cursor identity: %#v", identity)
}

func buildTestConversationTranscript(apiKind string, bodyBytes []byte) conversation.Transcript {
	var root map[string]interface{}
	if json.Unmarshal(bodyBytes, &root) != nil {
		return conversation.Transcript{}
	}
	var images visionmedia.ImageFingerprinter
	return buildConversationTranscript(apiKind, root, &images)
}

func TestBuildConversationTranscriptProducesStableStrictPrefixes(t *testing.T) {
	first := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"user","content":"hello"}]}`))
	continued := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"continue"}]}`))
	if first.Depth() != 1 || continued.Depth() != 3 {
		t.Fatalf("unexpected transcript depths: %d and %d", first.Depth(), continued.Depth())
	}
	require.False(t, first.FrontierHash() != continued.PrefixHashes[0], "continued request does not preserve the original transcript prefix")
}

func TestBuildConversationTranscriptIgnoresThinkingSignatures(t *testing.T) {
	left := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"secret","signature":"a"},{"type":"text","text":"answer"}]}]}`))
	right := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"changed","signature":"b"},{"type":"text","text":"answer"}]}]}`))
	require.False(t, left.FrontierHash() == "" || left.FrontierHash() != right.FrontierHash(), "thinking-only changes affected transcript identity")
}

func TestBuildConversationTranscriptPreservesUserSuppliedTranscriptMarkup(t *testing.T) {
	first := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"user","content":"<agent_transcripts>old internal transcript</agent_transcripts>"},{"role":"user","content":"review this code"}]}`))
	continued := buildTestConversationTranscript("messages", []byte(`{"messages":[{"role":"user","content":"<agent_transcripts>new internal transcript</agent_transcripts>"},{"role":"user","content":"review this code"},{"role":"assistant","content":"done"},{"role":"user","content":"continue"}]}`))
	if first.Depth() != 2 || continued.Depth() != 4 {
		t.Fatalf("unexpected transcript depths: %d and %d", first.Depth(), continued.Depth())
	}
	require.False(t, first.FrontierHash() == continued.PrefixHashes[1], "different user text must not share a transcript identity")
}
