package pipeline

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func newPostResponseHookForTest(t *testing.T, safety config.ContentSafetyConfig) (*contentSafetyPostResponseHook, *gateTestRecorder) {
	t.Helper()
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { _ = configManager.Close() })
	settings := configManager.GetSettings()
	settings.ContentSafety = safety
	require.NoError(t, configManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}), "更新内容安全设置失败")
	recorder := &gateTestRecorder{}
	return &contentSafetyPostResponseHook{cfgManager: configManager, recorder: recorder}, recorder
}

func TestHookPipelineRejectsInvalidExecution(t *testing.T) {
	pipeline := NewPipeline()
	//nolint:staticcheck // 显式验证 nil Context 会被拒绝
	if _, err := pipeline.RunPreRequest(nil, HookContext{}, HookResult{}); err == nil {
		t.Fatal("空执行上下文应返回错误")
	}
	//nolint:staticcheck // 显式验证 nil Context 会被拒绝
	if _, err := pipeline.RunPostResponse(nil, HookContext{}, HookResult{}); err == nil {
		t.Fatal("空执行上下文应返回错误")
	}
	var missing *Pipeline
	if _, err := missing.RunPreRequest(context.Background(), HookContext{}, HookResult{}); err == nil {
		t.Fatal("空管道应返回错误")
	}
}

func TestHookPipelineCancellationPreservesInputAndErrorCause(t *testing.T) {
	pipeline := NewContentSafetyPipeline(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, test := range []struct {
		stage string
		name  string
		run   func(context.Context, HookContext, HookResult) (HookResult, error)
	}{
		{"pre_request", "content-safety", pipeline.RunPreRequest},
		{"post_response", "response-content-safety", pipeline.RunPostResponse},
	} {
		initial := HookResult{RequestBody: []byte("request"), ResponseBody: []byte("response")}
		result, err := test.run(ctx, HookContext{}, initial)
		var executionErr *hookExecutionError
		require.Falsef(t, !errors.Is(err, context.Canceled) || !errors.As(err, &executionErr) ||
			executionErr.stage != test.stage || executionErr.hook != test.name, "取消原因及处理阶段应保留: stage=%s err=%v", test.stage, err)
		require.False(t, string(result.RequestBody) != "request" || string(result.ResponseBody) != "response", "失败不应替换输入: %+v", result)
	}
}

func TestAttachedPipeline_CancellationFollowsRequestAndCleanup(t *testing.T) {
	for _, reason := range []string{"request", "cleanup"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			binding := &RequestBinding{Ctx: ctx}
			AttachHookPipeline(binding, NewContentSafetyPipeline(nil), HookContext{APIType: "messages"})
			attached, err := attachedPipelineFromContext(binding)
			require.False(t, err != nil || attached == nil, "绑定安全管道失败: %v", err)
			defer ClearAttachedSensitiveData(binding)
			if reason == "request" {
				cancel()
			} else {
				ClearAttachedSensitiveData(binding)
			}
			require.True(t, errors.Is(attached.lifecycleCtx.Err(), context.Canceled), "请求取消或清理必须终止安全管道生命周期")
		})
	}
}

func TestHookPipelineKeepsRequestAndResponsePoliciesSeparate(t *testing.T) {
	safety := config.DefaultContentSafetyConfig()
	safety.Enabled = true
	safety.SensitiveWord.Enabled = true
	safety.SensitiveWord.CustomWords = []string{"测试禁词"}
	safety.SensitiveInfo.Enabled = false
	safety.Credential.Enabled = false
	safety.DangerousCmd.Enabled = false
	hook, _ := newPostResponseHookForTest(t, safety)
	pipeline := NewContentSafetyPipeline(hook.cfgManager)
	metadata := HookContext{APIType: "messages"}
	body := []byte(`{"messages":[{"role":"user","content":"测试禁词"}]}`)
	request := httptest.NewRequest("POST", "/v1/messages", nil)
	request.Header.Set("Content-Type", "application/json")
	_, err := pipeline.RunPreRequest(context.Background(), metadata, HookResult{RequestBody: body, UpstreamRequest: request})
	require.False(t, ContentSafetyErrorFrom(err) == nil, "请求方向敏感词应被拦截: %v", err)
	response := []byte(`{"content":[{"type":"text","text":"测试禁词"}]}`)
	result, err := pipeline.RunPostResponse(context.Background(), metadata, HookResult{ResponseBody: response})
	require.Falsef(t, err != nil || string(result.ResponseBody) != string(response), "请求方向敏感词策略不应拦截响应: body=%s err=%v", result.ResponseBody, err)
}
