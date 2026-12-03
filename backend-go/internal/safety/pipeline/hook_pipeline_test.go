package pipeline

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

func newPostResponseHookForTest(t *testing.T, safety config.ContentSafetyConfig) (*contentSafetyPostResponseHook, *gateTestRecorder) {
	t.Helper()
	configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("创建配置管理器失败: %v", err)
	}
	t.Cleanup(func() { _ = configManager.Close() })
	settings := configManager.GetSettings()
	settings.ContentSafety = safety
	if err := configManager.UpdateSettings(settings); err != nil {
		t.Fatalf("更新内容安全设置失败: %v", err)
	}
	recorder := &gateTestRecorder{}
	return &contentSafetyPostResponseHook{cfgManager: configManager, recorder: recorder}, recorder
}

func TestHookPipelineRejectsInvalidExecution(t *testing.T) {
	pipeline := NewPipeline()
	if _, err := pipeline.Run(context.Background(), HookStage("invalid"), HookContext{}, HookResult{}); err == nil {
		t.Fatal("无效阶段应返回错误")
	}
	if _, err := pipeline.Run(nil, HookStagePreRequest, HookContext{}, HookResult{}); err == nil {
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
		stage HookStage
		name  string
	}{
		{HookStagePreRequest, "content-safety"},
		{HookStagePostResponse, "response-content-safety"},
	} {
		initial := HookResult{RequestBody: []byte("request"), ResponseBody: []byte("response")}
		result, err := pipeline.Run(ctx, test.stage, HookContext{}, initial)
		var executionErr *HookExecutionError
		if !errors.Is(err, context.Canceled) || !errors.As(err, &executionErr) ||
			executionErr.Stage != test.stage || executionErr.Hook != test.name {
			t.Fatalf("取消原因及处理阶段应保留: stage=%s err=%v", test.stage, err)
		}
		if string(result.RequestBody) != "request" || string(result.ResponseBody) != "response" {
			t.Fatalf("失败不应替换输入: %+v", result)
		}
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
			if err != nil || attached == nil {
				t.Fatalf("绑定安全管道失败: %v", err)
			}
			defer ClearAttachedSensitiveData(binding)
			if reason == "request" {
				cancel()
			} else {
				ClearAttachedSensitiveData(binding)
			}
			if !errors.Is(attached.lifecycleCtx.Err(), context.Canceled) {
				t.Fatal("请求取消或清理必须终止安全管道生命周期")
			}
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
	if ContentSafetyErrorFrom(err) == nil {
		t.Fatalf("请求方向敏感词应被拦截: %v", err)
	}
	response := []byte(`{"content":[{"type":"text","text":"测试禁词"}]}`)
	result, err := pipeline.RunPostResponse(context.Background(), metadata, HookResult{ResponseBody: response})
	if err != nil || string(result.ResponseBody) != string(response) {
		t.Fatalf("请求方向敏感词策略不应拦截响应: body=%s err=%v", result.ResponseBody, err)
	}
}
