package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newContentSafetySnapshotForTest 按给定配置组装检测器快照。
// applyContentSafetySegments 会无条件调用三个检测器（words / info / credential），
// 缺一个就是 nil panic，所以这里统一建齐，避免各测试各漏一个。
func newContentSafetySnapshotForTest(t *testing.T, settings config.ContentSafetyConfig) *contentSafetySnapshot {
	t.Helper()
	words, err := sensitive.NewWordFilter(settings.SensitiveWord)
	require.NoError(t, err, "创建敏感词检测器失败: %v", err)
	info, err := sensitive.NewInfoDetector(settings.SensitiveInfo)
	require.NoError(t, err, "创建个人信息检测器失败: %v", err)
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	require.NoError(t, err, "创建凭据检测器失败: %v", err)
	return &contentSafetySnapshot{settings: settings, allow: buildAllowlistIndex(settings), words: words, info: info, credential: credential}
}

// TestSafetySegmentsMaskUserTextAcrossProtocols 锁定跨协议掩码契约：三种上游载荷形状
// （Claude messages / Responses input / Gemini contents）里的用户正文都要被改写，
// 助手历史同样脱敏，且只有改写后的用户文本进入观测 prompts。
func TestSafetySegmentsMaskUserTextAcrossProtocols(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = true
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.EnabledRules = []string{
		config.SensitiveInfoRulePhone,
		config.SensitiveInfoRuleEmail,
	}
	snapshot := newContentSafetySnapshotForTest(t, settings)

	tests := []struct {
		protocol string
		body     string
		masked   string
		original string
	}{
		{
			protocol: "messages",
			body:     `{"messages":[{"role":"assistant","content":"电话 13800138001"},{"role":"user","content":[{"type":"text","text":"电话 13800138000"}]}]}`,
			masked:   "MASKED_PHONE_",
			original: "13800138000",
		},
		{
			protocol: "responses",
			body:     `{"input":[{"role":"assistant","content":"电话 13800138001"},{"role":"user","content":[{"type":"input_text","text":"邮箱 test@example.com"}]}]}`,
			masked:   "MASKED_EMAIL_",
			original: "test@example.com",
		},
		{
			protocol: "gemini",
			body:     `{"contents":[{"role":"model","parts":[{"text":"电话 13800138001"}]},{"role":"user","parts":[{"text":"备用电话 13800138000"}]}]}`,
			masked:   "MASKED_PHONE_",
			original: "13800138000",
		},
	}

	for _, test := range tests {
		t.Run(test.protocol, func(t *testing.T) {
			var payload map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(test.body), &payload), "解析测试请求失败")
			segments, err := extractSafetySegments(test.protocol, payload)
			require.NoError(t, err, "提取片段失败: %v", err)
			require.False(t, len(segments) != 2 || segments[0].Source != safetySourceAssistant || segments[1].Source != safetySourceUser, "用户正文与助手历史都应进入敏感数据检查范围: %+v", segments)

			prompts := make([]string, 0, 1)
			changed, err := applyContentSafetySegments(context.Background(), HookContext{APIType: test.protocol}, segments, snapshot, nil, &prompts, false)
			require.NoError(t, err, "应用内容安全策略失败: %v", err)
			require.True(t, changed, "预期用户正文被掩码改写")
			raw, err := json.Marshal(payload)
			require.NoError(t, err, "序列化测试请求失败: %v", err)
			text := string(raw)
			assert.False(t, !strings.Contains(text, test.masked) || strings.Contains(text, test.original), "用户正文掩码结果不正确: %s", text)
			assert.False(t, strings.Contains(text, "13800138001"), "助手历史敏感信息未脱敏: %s", text)
			assert.False(t, len(prompts) != 1 || !strings.Contains(prompts[0], test.masked), "观测 prompts 应为掩码后的用户正文: %#v", prompts)
		})
	}
}

// TestSafetySegmentsBlockOnlyUserSensitiveWord 锁定敏感词只对用户/系统输入生效：
// 助手历史里出现敏感词是既有上下文，拦下来等于让整段会话无法继续。
func TestSafetySegmentsBlockOnlyUserSensitiveWord(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = true
	settings.SensitiveWord.CustomWords = []string{"危险词"}
	settings.SensitiveInfo.Enabled = false
	settings.Credential.Enabled = false
	snapshot := newContentSafetySnapshotForTest(t, settings)

	payload := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{"role": "assistant", "content": "危险词"},
			map[string]interface{}{"role": "user", "content": "普通内容"},
		},
	}
	segments, err := extractSafetySegments("messages", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	changed, err := applyContentSafetySegments(context.Background(), HookContext{APIType: "messages"}, segments, snapshot, nil, new([]string), false)
	require.False(t, err != nil || changed, "assistant 历史命中不应拦截或修改: changed=%v err=%v", changed, err)

	payload["messages"].([]interface{})[1].(map[string]interface{})["content"] = "用户包含危险词"
	segments, err = extractSafetySegments("messages", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	_, err = applyContentSafetySegments(context.Background(), HookContext{APIType: "messages"}, segments, snapshot, nil, new([]string), false)
	var safetyErr *ContentSafetyError
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.Code() != "SENSITIVE_WORD_BLOCKED", "用户命中错误 = %#v", err)
}

func TestExtractSafetySegmentsFindsToolResultsInAllProtocols(t *testing.T) {
	tests := []struct {
		apiType string
		body    string
	}{
		{apiType: "messages", body: `{"messages":[{"role":"user","content":[{"type":"text","text":"正常请求"},{"type":"tool_result","tool_use_id":"read_1","content":"API_KEY=sk-1234567890abcdefghijklmnop"}]}]}`},
		{apiType: "chat", body: `{"messages":[{"role":"user","content":"正常请求"},{"role":"tool","tool_call_id":"read_1","content":"API_KEY=sk-1234567890abcdefghijklmnop"}]}`},
		{apiType: "responses", body: `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"正常请求"}]},{"type":"function_call_output","call_id":"read_1","output":"API_KEY=sk-1234567890abcdefghijklmnop"}]}`},
		{apiType: "gemini", body: `{"contents":[{"role":"user","parts":[{"text":"正常请求"},{"functionResponse":{"name":"read_file","response":{"API_KEY":"sk-1234567890abcdefghijklmnop"}}}]}]}`},
	}

	for _, test := range tests {
		t.Run(test.apiType, func(t *testing.T) {
			var payload map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(test.body), &payload), "解析测试请求失败")
			segments, err := extractSafetySegments(test.apiType, payload)
			require.NoError(t, err, "提取片段失败: %v", err)
			var toolResult *SafetySegment
			for index := range segments {
				if segments[index].Source == safetySourceToolResult && segments[index].Mutable {
					toolResult = &segments[index]
					break
				}
			}
			require.False(t, toolResult == nil || !toolResult.Mutable || !strings.Contains(toolResult.Text, "sk-1234567890abcdefghijklmnop"), "工具结果片段不正确: %+v", segments)
		})
	}
}

func TestResponsesToolResult_TokenCountAndCredential(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.Credential.Enabled = true
	settings.Credential.EnabledRules = []string{config.CredentialRuleNamedSecret}
	snapshot := newContentSafetySnapshotForTest(t, settings)

	output := map[string]any{"type": "input_text", "text": `{"original_token_count":4096,"access_token":"fixture-12345"}`}
	item := map[string]any{"type": "function_call_output", "output": []any{output}}
	segments, err := extractSafetySegments("responses", map[string]any{"input": []any{item}})
	require.NoError(t, err)
	_, err = applyContentSafetySegments(t.Context(), HookContext{APIType: "responses"}, segments, snapshot, nil, new([]string), false)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(output["text"].(string)), &result))
	require.Equal(t, float64(4096), result["original_token_count"])
	require.Contains(t, result["access_token"], "MASKED_SECRET_")
	require.NotContains(t, output["text"], "fixture-12345")

	// 请求解码使用 json.Number。计数字段不能因为字段名含 token 就被整段阻断。
	numbered := map[string]any{"type": "input_text", "text": `{"original_token_count":4096}`}
	numberedItem := map[string]any{"type": "function_call_output", "output": []any{numbered}}
	root := map[string]any{"input": []any{numberedItem}}
	body, err := json.Marshal(root)
	require.NoError(t, err)
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&root))
	segments, err = extractSafetySegments("responses", root)
	require.NoError(t, err)
	_, err = applyContentSafetySegments(t.Context(), HookContext{APIType: "responses"}, segments, snapshot, nil, new([]string), false)
	require.NoError(t, err)
	decoded := numberedItem["output"].([]any)[0].(map[string]any)
	require.Equal(t, `{"original_token_count":4096}`, decoded["text"])
}

func TestToolResultCredentialIsBlockedWithoutMutatingPayload(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.Credential.Enabled = true
	settings.Credential.EnabledRules = []string{config.CredentialRuleAPIKey, config.CredentialRuleNamedSecret}
	snapshot := newContentSafetySnapshotForTest(t, settings)
	payload := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": []interface{}{
				map[string]interface{}{"type": "tool_result", "content": "API_KEY=sk-1234567890abcdefghijklmnop"},
			}},
		},
	}
	segments, err := extractSafetySegments("messages", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	_, err = applyContentSafetySegments(context.Background(), HookContext{APIType: "messages"}, segments, snapshot, nil, new([]string), false)
	var safetyErr *ContentSafetyError
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.Code() != "CREDENTIAL_BLOCKED", "工具结果凭据未被阻断: %v", err)
	body, _ := json.Marshal(payload)
	require.False(t, !strings.Contains(string(body), "sk-1234567890abcdefghijklmnop") || strings.Contains(string(body), "MASKED_CREDENTIAL"), "阻断前不应改写原始工具结果: %s", body)
}

func TestExtractorCoversAssistantHistoryWithoutTouchingUnrelatedFields(t *testing.T) {
	payload := map[string]interface{}{
		"metadata": map[string]interface{}{"note": "user@example.com"},
		"messages": []interface{}{
			map[string]interface{}{"role": "assistant", "content": "assistant@example.com"},
			map[string]interface{}{"role": "user", "content": "user@example.com"},
		},
	}
	segments, err := extractSafetySegments("chat", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	require.False(t, len(segments) != 2 || segments[0].Text != "assistant@example.com" || segments[0].Path != "messages[0].content" ||
		segments[1].Text != "user@example.com" || segments[1].Path != "messages[1].content", "精确提取范围错误: %+v", segments)
}

func TestPayloadProtocolUsesConvertedUpstreamShape(t *testing.T) {
	tests := []struct {
		entry       string
		serviceType string
		want        string
	}{
		{entry: "messages", serviceType: "openai", want: "chat"},
		{entry: "messages", serviceType: "gemini", want: "gemini"},
		{entry: "responses", serviceType: "claude", want: "messages"},
		{entry: "gemini", serviceType: "openai", want: "chat"},
		{entry: "chat", serviceType: "claude", want: "chat"},
		// Images 入口不做协议转换：渠道常配 ServiceType=openai，若被映射成 chat，
		// images 载荷会被当 Chat Completions 解析而检查全部落空。
		{entry: "images", serviceType: "openai", want: "images"},
		{entry: "images", serviceType: "claude", want: "images"},
	}
	for _, test := range tests {
		if got := PayloadProtocolForServiceType(test.serviceType, test.entry); got != test.want {
			t.Errorf("入口 %s / 渠道 %s 的载荷协议 = %s，期望 %s", test.entry, test.serviceType, got, test.want)
		}
	}
}

func TestExtractResponseToolArgumentsUsesProtocolFieldsOnly(t *testing.T) {
	payload := map[string]interface{}{
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": "PASSWORD=normal-prose-value"},
			map[string]interface{}{"type": "tool_use", "input": map[string]interface{}{"value": "PASSWORD=actual-tool-value"}},
		},
		"metadata": map[string]interface{}{"arguments": "PASSWORD=metadata-value"},
	}
	segments := extractResponseToolArgumentSegments("messages", payload)
	require.False(t, len(segments) != 2 || segments[0].Text != "value" || !strings.Contains(segments[1].Text, "actual-tool-value") || segments[1].Source != safetySourceToolArgument, "工具参数提取范围错误: %+v", segments)
}

func TestContentSafetyPipelineReplacesRequestBodyAndHonorsSettings(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()

	settings := configManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveWord.Enabled = false
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	require.NoError(t, configManager.UpdateSettings(settings), "更新内容安全设置失败")
	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "messages", Model: "test"})

	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewBufferString(`{"messages":[{"role":"user","content":"联系电话 13800138000"}]}`))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, runAttachedPreRequestHooks(context.Background(), c, req, "channel"), "请求前 Hook 执行失败")
	prepared, ok := PreparedRequestBody(req)
	require.False(t, !ok || !strings.Contains(string(prepared), "MASKED_PHONE_") || strings.Contains(string(prepared), "13800138000"), "未复用处理后的脱敏正文: %s", prepared)
	again, ok := PreparedRequestBody(req)
	require.False(t, !ok || &again[0] != &prepared[0], "处理后的正文不应被再次复制")
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err, "读取替换后的请求体失败: %v", err)
	require.False(t, !strings.Contains(string(body), "MASKED_PHONE_") || strings.Contains(string(body), "13800138000"), "上游请求体未掩码: %s", body)
	require.False(t, req.ContentLength != int64(len(body)), "ContentLength = %d，实际长度 = %d", req.ContentLength, len(body))
	require.True(t, bytes.Equal(body, prepared), "借用正文与实际转发内容不一致")
	if _, ok := PreparedRequestBody(req); ok {
		t.Fatal("已消费的正文不能再作为完整处理结果复用")
	}

	settings.ContentSafety.SensitiveInfo.Enabled = false
	require.NoError(t, configManager.UpdateSettings(settings), "关闭敏感信息设置失败")
	// 热更新从下一个请求生效；同一请求的多次检查使用已固定的设置快照。
	ClearAttachedSensitiveData(c)
	c = &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "messages", Model: "test"})
	req = httptest.NewRequest("POST", "/v1/messages", bytes.NewBufferString(`{"messages":[{"role":"user","content":"请联系 18012345523"}]}`))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, runAttachedPreRequestHooks(context.Background(), c, req, "channel"), "关闭开关后 Hook 执行失败")
	body, _ = io.ReadAll(req.Body)
	require.False(t, string(body) != `{"messages":[{"role":"user","content":"请联系 18012345523"}]}`, "关闭敏感信息设置后请求体不应发生任何改写: %s", body)
}

func TestDisabledContentSafetyPreservesRequestBytesAndMetadata(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()

	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "messages", Model: "test"})

	original := []byte("{\n  \"messages\": [{\"role\": \"user\", \"content\": \"user@example.com\"}]\n}\n")
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(original))
	req.Header.Set("Content-Type", "application/json")
	originalLength := req.ContentLength
	originalGetBody := req.GetBody
	require.NoError(t, runAttachedPreRequestHooks(context.Background(), c, req, "channel"), "默认关闭时请求前 Hook 不应报错")
	if _, ok := PreparedRequestBody(req); ok {
		t.Fatal("未启用 Hook 时不应声明存在处理后的正文")
	}
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err, "读取请求体失败: %v", err)
	require.True(t, bytes.Equal(body, original), "默认关闭时请求字节被改变:\n%s", body)
	require.Falsef(t, req.ContentLength != originalLength || (req.GetBody == nil) != (originalGetBody == nil), "默认关闭时请求元数据被改变: ContentLength=%d GetBodyNil=%v", req.ContentLength, req.GetBody == nil)
}

func TestPreparedRequestBodyUsesCurrentRequestInsteadOfCache(t *testing.T) {
	owner := &attachedHookPipeline{preRequestCache: &attachedPreRequestCache{output: []byte("旧上游正文")}}
	current := []byte("当前请求正文")
	req := httptest.NewRequest("POST", "/", bytes.NewReader(current))
	markCheckedPreRequestBody(req, owner, "messages", current)
	got, ok := PreparedRequestBody(req)
	require.False(t, !ok || !bytes.Equal(got, current), "错误地复用了其他上游尝试的缓存: %s", got)
	req.Header.Set("Content-Type", "application/octet-stream")
	if _, ok := PreparedRequestBody(req); ok {
		t.Fatal("正文元数据发生变化后不应复用处理结果")
	}
}

func TestContentSafetyPostResponseBlocksExecutableContexts(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	enableDangerousCmdForTest(t, configManager)
	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "chat", Model: "test"})

	tests := []struct {
		name      string
		body      string
		wantBlock bool
	}{
		{
			name:      "代码块",
			body:      "{\"choices\":[{\"message\":{\"content\":\"执行：\\n```sh\\nrm -rf /\\n```\"}}]}",
			wantBlock: false,
		},
		{
			name:      "普通解释",
			body:      `{"choices":[{"message":{"content":"rm -rf / 是危险命令，请勿执行"}}]}`,
			wantBlock: false,
		},
		{
			name:      "工具参数",
			body:      `{"choices":[{"message":{"tool_calls":[{"function":{"name":"shell","arguments":"{\"command\":\"rm -rf /\"}"}}]}}]}`,
			wantBlock: true,
		},
		{
			name:      "工具返回内容",
			body:      `{"tool_result":{"content":"rm -rf / 是历史输出，没有执行"}}`,
			wantBlock: false,
		},
		{
			name:      "自定义工具原始安全脚本",
			body:      `{"output":[{"type":"custom_tool_call","name":"shell","input":"{ echo safe; }"}]}`,
			wantBlock: false,
		},
		{
			name:      "自定义工具原始危险脚本",
			body:      `{"output":[{"type":"custom_tool_call","name":"shell","input":"{ rm -rf /; }"}]}`,
			wantBlock: true,
		},
		{
			name:      "畸形函数参数",
			body:      `{"choices":[{"message":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"shell","arguments":"{\"command\":\"rm -rf /\""}}]}}]}`,
			wantBlock: true,
		},
		{
			name:      "工具结构标识不是命令",
			body:      `{"choices":[{"message":{"tool_calls":[{"id":"rm -rf /","type":"function","function":{"name":"shell","arguments":"{\"command\":\"echo safe\"}"}}]}}]}`,
			wantBlock: false,
		},
		{
			name:      "未知工具中的命令字段",
			body:      `{"content":[{"type":"tool_use","name":"custom_search","input":{"command":"rm -rf /"}}]}`,
			wantBlock: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := RunAttachedPostResponseHooks(context.Background(), c, []byte(tt.body), nil)
			var safetyErr *ContentSafetyError
			blocked := errors.As(err, &safetyErr)
			require.False(t, blocked != tt.wantBlock, "blocked=%v err=%v，期望 %v", blocked, err, tt.wantBlock)
			if blocked && safetyErr.Code() != "DANGEROUS_COMMAND_BLOCKED" {
				t.Fatalf("错误码 = %q", safetyErr.Code())
			}
		})
	}
}

func TestContentSafetyPostResponseHonorsDisabledSetting(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	settings := configManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.DangerousCmd.Enabled = false
	require.NoError(t, configManager.UpdateSettings(settings), "关闭危险命令检测失败")
	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "messages"})
	body := []byte("{\"content\":[{\"type\":\"text\",\"text\":\"```sh\\nrm -rf /\\n```\"}]}")
	if _, err := RunAttachedPostResponseHooks(context.Background(), c, body, nil); err != nil {
		t.Fatalf("关闭危险命令检测后不应拦截: %v", err)
	}
}

func TestContentSafetyStreamOnlyChecksExecutionTools(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	enableDangerousCmdForTest(t, configManager)
	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "messages", Stream: true})
	require.NoError(t, FeedAttachedStreamText(c, "```sh\nrm -rf"), "前缀不应立即拦截")
	err = FeedAttachedStreamText(c, " /\n```")
	require.NoError(t, err, "完整 Markdown 示例应直接放行: %v", err)
	start := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{}}}\n\n"
	require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, "messages.content_block.1", "", "Bash"))
	if sent, err := RestoreAttachedSSEEvent(c, start); err != nil || sent != "" {
		t.Fatalf("待审核的工具开始事件不能提前交付: sent=%q err=%v", sent, err)
	}
	arguments := `{"command":"echo safe"}`
	delta := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"echo safe\\\"}\"}}\n\n"
	require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, "messages.content_block.1", arguments))
	if sent, err := RestoreAttachedSSEEvent(c, delta); err != nil || sent != "" {
		t.Fatalf("工具参数完整后仍应等待调用结束: sent=%q err=%v", sent, err)
	}
	stop := "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n"
	if sent, err := RestoreAttachedSSEEvent(c, stop); err != nil || sent != start+delta+stop {
		t.Fatalf("审核通过后应原序交付全部工具事件: sent=%q err=%v", sent, err)
	}
	require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, "messages.content_block.2", `{"command":"rm -rf`, "Bash"))
	err = FeedAttachedStreamToolArgumentsForKey(c, "messages.content_block.2", ` /"}`)
	var safetyErr *ContentSafetyError
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.Code() != "DANGEROUS_COMMAND_BLOCKED", "跨 chunk 执行命令检测错误 = %v", err)
	attached, err := attachedPipelineFromContext(c)
	require.NoError(t, err)
	masked := maskTestValue(t, attached.vault, "CUSTOM", "rm -rf /")
	err = FeedAttachedStreamToolArgumentsSnapshot(c, "messages.content_block.3", `{"command":"`+masked+`"}`, "Bash")
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.Command != "rm -rf /", "必须审核还原后的执行命令: %v", err)
	body := []byte(`{"content":[{"type":"tool_use","name":"Bash","input":{"command":"` + masked + `"}}]}`)
	_, err = RunAttachedPostResponseHooks(context.Background(), c, body, nil)
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.Command != "rm -rf /", "非流式响应也必须审核还原后的执行命令: %v", err)
}

func TestContentSafetyStreamToolArgumentsAndProtocolError(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	enableDangerousCmdForTest(t, configManager)
	pipeline := NewContentSafetyPipeline(configManager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "chat", Stream: true})
	require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, defaultStreamToolArgumentKey, `{"command":"rm -rf `, "Bash"), "不完整工具参数不应拦截")
	err = FeedAttachedStreamToolArgumentsForKey(c, defaultStreamToolArgumentKey, `/"}`)
	var safetyErr *ContentSafetyError
	require.True(t, errors.As(err, &safetyErr), "完整工具参数未拦截: %v", err)
	encoded, err := ContentSafetySSE(c, safetyErr, false)
	require.NoError(t, err, "写出 Chat 流错误失败: %v", err)
	body := string(encoded)
	require.False(t, !strings.Contains(body, `"type":"content_safety_error"`) || !strings.Contains(body, "DANGEROUS_COMMAND_BLOCKED"), "Chat 流错误格式不正确: %s", body)

	for _, testCase := range []struct {
		name     string
		input    string
		rawInput bool
		wantErr  bool
	}{
		{name: "原始安全脚本", input: "{ echo safe; }", rawInput: true},
		{name: "原始危险脚本", input: "{ rm -rf /; }", rawInput: true, wantErr: true},
		{name: "未完成 JSON", input: `{"command":"echo safe"`, wantErr: true},
		{name: "空函数参数"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			context := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(context, pipeline, HookContext{APIType: "responses", Stream: true})
			t.Cleanup(func() { ClearAttachedSensitiveData(context) })
			var err error
			if testCase.rawInput {
				err = FeedAttachedStreamToolInput(context, "tool", testCase.input, true, "shell")
			} else {
				err = FeedAttachedStreamToolArgumentsSnapshot(context, "tool", testCase.input, "shell")
			}
			require.False(t, (err != nil) != testCase.wantErr, "工具输入审核结果不符: %v", err)
		})
	}
}

func TestContentSafetyPipelineRecordsPreResponseAndStreamBlocks(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	settings := configManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveWord.Enabled = true
	settings.ContentSafety.SensitiveWord.CustomWords = []string{"仅用于记录测试的禁词"}
	settings.ContentSafety.DangerousCmd.Enabled = true
	settings.ContentSafety.DangerousCmd.EnabledRules = allDangerousCmdRulesForTest()
	require.NoError(t, configManager.UpdateSettings(settings), "更新内容安全设置失败")

	store, err := sensitive.NewBlockedStore(filepath.Join(t.TempDir(), "blocked.db"))
	require.NoError(t, err, "创建拦截记录存储失败: %v", err)
	defer store.Close()
	pipeline := NewContentSafetyPipelineWithRecorder(configManager, store)
	preContext := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(preContext, pipeline, HookContext{APIType: "messages", Model: "claude-test"})
	preRequest := httptest.NewRequest("POST", "/v1/messages", bytes.NewBufferString(
		`{"messages":[{"role":"user","content":"包含仅用于记录测试的禁词"}]}`,
	))
	preRequest.Header.Set("Content-Type", "application/json")
	preRequest.Header.Set("X-Request-Id", "req-pre")
	err = runAttachedPreRequestHooks(context.Background(), preContext, preRequest, "messages-primary")
	var safetyErr *ContentSafetyError
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.BlockType != sensitive.BlockTypeSensitiveWord, "请求前拦截错误 = %v", err)
	require.NoError(t, AssignAttachedConversation(context.Background(), preContext, "conv-shared"), "关联请求前拦截记录失败")
	postContext := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(postContext, pipeline, HookContext{APIType: "chat", Model: "gpt-test"})
	postRequest := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewBufferString(
		`{"messages":[{"role":"user","content":"普通请求"}]}`,
	))
	postRequest.Header.Set("Content-Type", "application/json")
	postRequest.Header.Set("X-Oai-Request-Id", "req-post")
	require.NoError(t, runAttachedPreRequestHooks(context.Background(), postContext, postRequest, "chat-primary"), "准备响应拦截元数据失败")
	require.NoError(t, AssignAttachedConversation(context.Background(), postContext, "conv-shared"), "关联响应拦截记录失败")
	_, err = RunAttachedPostResponseHooks(context.Background(), postContext,
		[]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"Bash","arguments":"{\"command\":\"rm -rf /\"}"}}]}}]}`), nil)
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.BlockType != sensitive.BlockTypeDangerousCmd, "非流式响应拦截错误 = %v", err)
	streamContext := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(streamContext, pipeline, HookContext{APIType: "responses", Model: "codex-test", Stream: true})
	streamRequest := httptest.NewRequest("POST", "/v1/responses", bytes.NewBufferString(`{"input":"普通请求"}`))
	streamRequest.Header.Set("Content-Type", "application/json")
	streamRequest.Header.Set("X-Request-Id", "req-stream")
	require.NoError(t, runAttachedPreRequestHooks(context.Background(), streamContext, streamRequest, "responses-primary"), "准备流式拦截元数据失败")
	require.NoError(t, AssignAttachedConversation(context.Background(), streamContext, "conv-shared"), "关联流式拦截记录失败")
	require.NoError(t, FeedAttachedStreamToolArgumentsForKey(streamContext, "responses.tool.0", `{"command":"rm -rf`, "Bash"), "危险命令前缀不应提前拦截")
	err = FeedAttachedStreamToolArgumentsForKey(streamContext, "responses.tool.0", ` /"}`)
	require.False(t, !errors.As(err, &safetyErr) || safetyErr.BlockType != sensitive.BlockTypeDangerousCmd, "流式响应拦截错误 = %v", err)

	page, err := store.List(context.Background(), sensitive.BlockedLogListOptions{Page: 1, PageSize: 10})
	require.NoError(t, err, "查询拦截记录失败: %v", err)
	if page.Total != 3 || len(page.Logs) != 3 {
		t.Fatalf("拦截记录数量 = %d/%d，期望 3: %+v", page.Total, len(page.Logs), page.Logs)
	}
	byRequestID := make(map[string]sensitive.BlockedLog, len(page.Logs))
	for _, entry := range page.Logs {
		require.False(t, entry.ConversationID != "conv-shared", "拦截记录未关联同一会话: %+v", entry)
		byRequestID[entry.RequestID] = entry
	}
	assertBlockedLogMetadata(t, byRequestID["req-pre"], "messages", sensitive.BlockTypeSensitiveWord, "messages-primary", "claude-test")
	assertBlockedLogMetadata(t, byRequestID["req-post"], "chat", sensitive.BlockTypeDangerousCmd, "chat-primary", "gpt-test")
	assertBlockedLogMetadata(t, byRequestID["req-stream"], "responses", sensitive.BlockTypeDangerousCmd, "responses-primary", "codex-test")
}

func TestContentSafetyPipelineReturnsRecorderFailure(t *testing.T) {
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	defer configManager.Close()
	enableDangerousCmdForTest(t, configManager)
	store, err := sensitive.NewBlockedStore(filepath.Join(t.TempDir(), "blocked.db"))
	require.NoError(t, err, "创建拦截记录存储失败: %v", err)
	require.NoError(t, store.Close(), "关闭拦截记录存储失败")

	pipeline := NewContentSafetyPipelineWithRecorder(configManager, store)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, HookContext{APIType: "chat", Model: "test", RequestID: "req-closed"})
	// 危险命令只检查执行工具的参数（普通文本中的代码块不再作为命令审核），因此用 Bash 工具调用承载危险命令。
	_, err = RunAttachedPostResponseHooks(context.Background(), c,
		[]byte(`{"choices":[{"message":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"rm -rf /\"}"}}]}}]}`), nil)
	var safetyErr *ContentSafetyError
	require.True(t, errors.As(err, &safetyErr), "存储失败后内容安全错误丢失: %v", err)
	require.True(t, errors.Is(err, sensitive.ErrBlockedStoreClosed), "存储失败未显式返回: %v", err)
}

func assertBlockedLogMetadata(t *testing.T, entry sensitive.BlockedLog, apiType, blockType, channel, model string) {
	t.Helper()
	require.False(t, entry.RequestID == "" || entry.APIType != apiType || entry.BlockType != blockType ||
		entry.ChannelName != channel || entry.Model != model || entry.RuleName == "" || entry.PromptSnippet == "", "拦截记录元数据不完整: %+v", entry)
}

func TestExtractSafetySegmentsCoversImagesJSONPrompt(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = true
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.Mode = config.ContentSafetyModeMask
	settings.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	snapshot := newContentSafetySnapshotForTest(t, settings)

	payload := map[string]interface{}{
		"model":  "gpt-image-1",
		"prompt": "把电话 18012345523 写在海报上",
		"size":   "1024x1024",
		"user":   "tenant-42",
	}
	segments, err := extractSafetySegments("images", payload)
	require.NoError(t, err, "提取 images 片段失败: %v", err)
	// size / model / n 是枚举或数值，user 是终端用户标识而非正文，都不该进检查范围。
	require.False(t, len(segments) != 1 || segments[0].Path != "prompt" || segments[0].Source != safetySourceUser, "images 片段提取范围错误: %+v", segments)

	prompts := make([]string, 0, 1)
	changed, err := applyContentSafetySegments(context.Background(), HookContext{APIType: "images"}, segments, snapshot, nil, &prompts, false)
	require.NoError(t, err, "应用内容安全策略失败: %v", err)
	require.True(t, changed, "预期 prompt 被掩码改写")
	prompt, _ := payload["prompt"].(string)
	require.False(t, !strings.Contains(prompt, "MASKED_PHONE_") || strings.Contains(prompt, "13800138000"), "images prompt 未掩码: %q", prompt)
	require.False(t, payload["user"] != "tenant-42" || payload["size"] != "1024x1024", "非正文字段不应被改写: %+v", payload)
}

func enableDangerousCmdForTest(t *testing.T, configManager *config.ConfigManager) {
	t.Helper()
	settings := configManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.DangerousCmd.Enabled = true
	settings.ContentSafety.DangerousCmd.EnabledRules = allDangerousCmdRulesForTest()
	require.NoError(t, configManager.UpdateSettings(settings), "启用危险命令测试规则失败")
}

func allDangerousCmdRulesForTest() []string {
	return []string{
		config.DangerousCmdRuleDestructive,
		config.DangerousCmdRuleDownloadExecute,
		config.DangerousCmdRuleReverseShell,
		config.DangerousCmdRulePrivilegeEscalation,
		config.DangerousCmdRuleEnvironmentTampering,
	}
}

func TestStreamCandidateFinishKeepsOtherArgumentsPending(t *testing.T) {
	for _, protocol := range []struct {
		api    string
		prefix string
		field  string
		finish string
	}{
		{api: "chat", prefix: "chat.choice.", field: "choices", finish: "finish_reason"},
		{api: "gemini", prefix: "gemini.candidate.", field: "candidates", finish: "finishReason"},
	} {
		t.Run(protocol.api, func(t *testing.T) {
			manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
			require.NoError(t, err)
			defer manager.Close()
			enableDangerousCmdForTest(t, manager)
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, NewContentSafetyPipeline(manager), HookContext{APIType: protocol.api, Stream: true})
			defer ClearAttachedSensitiveData(c)
			require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, protocol.prefix+"1.tool.0", `{"command":"echo`, "Bash"))
			finish := func(index int) error {
				body, err := json.Marshal(map[string]any{
					protocol.field: []any{map[string]any{"index": index, protocol.finish: "stop"}},
				})
				if err != nil {
					return err
				}
				_, err = RestoreAttachedSSEEvent(c, "data: "+string(body)+"\n\n")
				return err
			}
			require.NoError(t, finish(0), "候选 0 结束不应检查候选 1 的半段 JSON")
			require.NoError(t, FeedAttachedStreamToolArgumentsForKey(c, protocol.prefix+"1.tool.0", ` ok"}`, "Bash"))
			require.NoError(t, finish(1))
		})
	}
}

func TestStreamCandidatesKeepIndependentCodeBlocks(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	defer manager.Close()
	enableDangerousCmdForTest(t, manager)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, NewContentSafetyPipeline(manager), HookContext{APIType: "chat", Stream: true})
	defer ClearAttachedSensitiveData(c)
	for _, fragment := range []struct{ key, text string }{
		{"chat.choice.0.", "```sh\n"},
		{"chat.choice.1.", "rm -rf /\n"},
		{"chat.choice.0.", "echo ok\n```"},
		{"chat.choice.1.", "```sh\nrm -rf /\n"},
	} {
		require.NoError(t, FeedAttachedStreamTextForKey(c, fragment.key, fragment.text), "不同候选的代码块不能互相拼接或提前结束")
	}
	require.NoError(t, FinishAttachedStreamSafetyEvent(c, `data: {"choices":[{"index":0,"finish_reason":"stop"}]}`), "候选 0 结束不应触发候选 1 的未闭合代码块")
	err = FinishAttachedStreamSafetyEvent(c, `data: {"choices":[{"index":1,"finish_reason":"stop"}]}`)
	require.NoError(t, err, "不同候选的正文示例均应放行: %v", err)
}

// TestCustomRulesOverlapMaskWithoutLeakOrFailure 锁定两条自定义规则命中区间重叠时：
// 请求不失败，且每个被任一规则命中过的字符都被掩码；重叠命中合并为先开始者规则的\n// 一个占位符，避免两个占位符背靠背被校验判为粘连。
func TestCustomRulesOverlapMaskWithoutLeakOrFailure(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = false
	settings.Credential.Enabled = false
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.CustomRules = config.CustomRulesConfig{Enabled: true, Rules: []config.CustomRuleItem{
		{Name: "proj", Type: "PROJ", Pattern: `ALPHA-BRAVO`},
		{Name: "code", Type: "CODE", Pattern: `BRAVO-[0-9]`},
	}}
	snapshot := newContentSafetySnapshotForTest(t, settings)
	custom, err := sensitive.NewCustomDetector(settings.CustomRules)
	require.NoError(t, err, "创建自定义规则检测器失败: %v", err)
	snapshot.custom = custom

	payload := map[string]interface{}{"messages": []interface{}{
		map[string]interface{}{"role": "user", "content": "代号 ALPHA-BRAVO-7 已确认"},
	}}
	segments, err := extractSafetySegments("messages", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	prompts := make([]string, 0, 1)
	changed, err := applyContentSafetySegments(context.Background(), HookContext{APIType: "messages"}, segments, snapshot, nil, &prompts, false)
	require.NoError(t, err, "重叠的自定义规则不应使请求失败: %v", err)
	require.True(t, changed, "预期命中被掩码改写")
	raw, err := json.Marshal(payload)
	require.NoError(t, err, "序列化测试请求失败: %v", err)
	text := string(raw)
	for _, leaked := range []string{"ALPHA", "BRAVO", "-7"} {
		assert.False(t, strings.Contains(text, leaked), "重叠命中后仍泄漏 %q: %s", leaked, text)
	}
	assert.False(t, strings.Count(text, "MASKED_PROJ_") != 1 || strings.Contains(text, "MASKED_CODE_"), "重叠命中应合并为先开始者规则的一个占位符: %s", text)
}

// TestCustomRulesTouchingMatchesMaskWithoutGluedPlaceholders 锁定同一规则的连续命中
// （正则逐字符匹配）不会生成背靠背的占位符：那会被占位符校验判为粘连而拒绝请求。
func TestCustomRulesTouchingMatchesMaskWithoutGluedPlaceholders(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = false
	settings.Credential.Enabled = false
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.CustomRules = config.CustomRulesConfig{Enabled: true, Rules: []config.CustomRuleItem{
		{Name: "digit", Type: "DIGIT", Pattern: `[0-9]`},
	}}
	snapshot := newContentSafetySnapshotForTest(t, settings)
	custom, err := sensitive.NewCustomDetector(settings.CustomRules)
	require.NoError(t, err, "创建自定义规则检测器失败: %v", err)
	snapshot.custom = custom

	payload := map[string]interface{}{"messages": []interface{}{
		map[string]interface{}{"role": "user", "content": "编号 4096 与 7"},
	}}
	segments, err := extractSafetySegments("messages", payload)
	require.NoError(t, err, "提取片段失败: %v", err)
	prompts := make([]string, 0, 1)
	if _, err := applyContentSafetySegments(context.Background(), HookContext{APIType: "messages"}, segments, snapshot, nil, &prompts, false); err != nil {
		t.Fatalf("连续命中不应使请求失败: %v", err)
	}
	raw, _ := json.Marshal(payload)
	text := string(raw)
	assert.False(t, strings.Count(text, "MASKED_DIGIT_") != 2 || strings.Contains(text, "4096") || strings.Contains(text, "编号 4") || strings.Contains(text, "与 7"), "预期 4096 与 7 各合并为一个占位符且无原文残留: %s", text)
}
