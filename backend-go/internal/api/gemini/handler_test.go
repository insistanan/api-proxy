package gemini

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

func TestGeminiFailover_RateLimitUsesResourceExhausted(t *testing.T) {
	for _, fuzzy := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/test:generateContent", nil)
		failure := &proxycore.FailoverError{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"message":"upstream detail"}}`)}
		writeGeminiFailoverError(c, failure, "All channels failed", fuzzy)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "0", w.Header().Get("Retry-After"))
		var response types.GeminiError
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.Equal(t, "RESOURCE_EXHAUSTED", response.Error.Status)
		require.Equal(t, !fuzzy, strings.Contains(response.Error.Message, "upstream detail"))
	}
}

func TestHandler_RequiresProxyAccessKeyEvenWhenGeminiKeyProvided(t *testing.T) {
	gin.SetMode(gin.TestMode)

	envCfg := &config.EnvConfig{
		ProxyAccessKey:     "secret-key",
		MaxRequestBodySize: 1024 * 1024,
	}

	r := gin.New()
	r.POST("/v1beta/models/*modelAction", Handler(envCfg, nil, nil))

	t.Run("x-goog-api-key does not bypass proxy auth", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.0-flash:generateContent", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", "any-gemini-key")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		require.False(t, w.Code != http.StatusUnauthorized, "status = %d, want %d", w.Code, http.StatusUnauthorized)
	})

	t.Run("query key does not bypass proxy auth", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.0-flash:generateContent?key=any-gemini-key", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		require.False(t, w.Code != http.StatusUnauthorized, "status = %d, want %d", w.Code, http.StatusUnauthorized)
	})
}

// TestHandler_ActionDispatch 验证 /v1beta/models/*modelAction 按方法分发：
// 未代理的方法显式拒绝（不再静默改写成 generateContent），countTokens 本地估算。
func TestHandler_ActionDispatch(t *testing.T) {
	gin.SetMode(gin.TestMode)

	envCfg := &config.EnvConfig{
		ProxyAccessKey:     "secret-key",
		MaxRequestBodySize: 1024 * 1024,
	}
	r := gin.New()
	r.POST("/v1beta/models/*modelAction", Handler(envCfg, nil, nil))

	doRequest := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", "secret-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	t.Run("未支持的方法返回明确的 Gemini 错误", func(t *testing.T) {
		w := doRequest("/v1beta/models/gemini-2.0-flash:embedContent", `{"contents":[]}`)
		require.False(t, w.Code != http.StatusBadRequest, "status = %d, want %d", w.Code, http.StatusBadRequest)
		var geminiErr types.GeminiError
		if err := json.Unmarshal(w.Body.Bytes(), &geminiErr); err != nil {
			t.Fatalf("响应不是 Gemini 错误信封: %v, body=%s", err, w.Body.String())
		}
		assert.False(t, geminiErr.Error.Status != "INVALID_ARGUMENT", "status = %q, want INVALID_ARGUMENT", geminiErr.Error.Status)
		assert.False(t, geminiErr.Error.Code != http.StatusBadRequest, "code = %d, want %d", geminiErr.Error.Code, http.StatusBadRequest)
		assert.Falsef(t, !strings.Contains(geminiErr.Error.Message, "embedContent"), "错误消息应回显请求的方法名，实际: %s", geminiErr.Error.Message)
	})

	t.Run("缺少方法名返回错误", func(t *testing.T) {
		w := doRequest("/v1beta/models/gemini-2.0-flash", `{"contents":[]}`)
		require.False(t, w.Code != http.StatusBadRequest, "status = %d, want %d", w.Code, http.StatusBadRequest)
	})

	t.Run("countTokens 本地估算且不访问上游", func(t *testing.T) {
		w := doRequest("/v1beta/models/gemini-2.0-flash:countTokens",
			`{"contents":[{"parts":[{"text":"hello world"}]}]}`)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d, body=%s", w.Code, http.StatusOK, w.Body.String())
		}
		var resp struct {
			TotalTokens int `json:"totalTokens"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("解析响应失败: %v, body=%s", err, w.Body.String())
		}
		assert.False(t, resp.TotalTokens <= 0, "totalTokens = %d, want > 0", resp.TotalTokens)
	})

	t.Run("countTokens 也需要代理访问密钥", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.0-flash:countTokens", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("x-goog-api-key", "any-gemini-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.False(t, w.Code != http.StatusUnauthorized, "status = %d, want %d", w.Code, http.StatusUnauthorized)
	})

	t.Run("countTokens 支持完整生成请求", func(t *testing.T) {
		w := doRequest("/v1beta/models/gemini-2.0-flash:countTokens",
			`{"generateContentRequest":{"contents":[{"parts":[{"text":"hello world"}]}],"systemInstruction":{"parts":[{"text":"请用中文回答"}]},"tools":[{"functionDeclarations":[{"name":"search","parameters":{"type":"object"}}]}]}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("状态码 = %d，预期 200，响应 = %s", w.Code, w.Body.String())
		}
		var resp struct {
			TotalTokens int `json:"totalTokens"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), "解析响应失败")
		require.False(t, resp.TotalTokens < 150, "完整请求的工具声明未计入: totalTokens = %d", resp.TotalTokens)
	})

	t.Run("countTokens 拒绝错误的请求结构", func(t *testing.T) {
		for _, body := range []string{
			``, `null`, `{}`, `{"contents":"hello"}`,
			`{"contents":[null]}`, `{"contents":[{"parts":"hello"}]}`,
			`{"contents":[{"parts":[null]}]}`, `{"contents":[{"parts":[{"text":123}]}]}`,
			`{"generateContentRequest":null}`, `{"generateContentRequest":"hello"}`,
			`{"generateContentRequest":{"contents":"hello"}}`,
		} {
			w := doRequest("/v1beta/models/gemini-2.0-flash:countTokens", body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("请求 %q 的状态码 = %d，预期 400，响应 = %s", body, w.Code, w.Body.String())
			}
			var geminiErr types.GeminiError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &geminiErr), "解析错误响应失败")
			require.False(t, geminiErr.Error.Code != http.StatusBadRequest || geminiErr.Error.Status != "INVALID_ARGUMENT" || geminiErr.Error.Message == "", "请求 %q 未返回明确的 Gemini 错误: %+v", body, geminiErr.Error)
		}
	})
}

func TestBuildProviderRequest_StripThoughtSignature(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name                     string
		stripThoughtSignature    bool
		injectDummyThoughtSig    bool
		inputThoughtSignature    string
		expectedThoughtSignature string
	}{
		{
			name:                     "StripThoughtSignature=true 移除字段",
			stripThoughtSignature:    true,
			injectDummyThoughtSig:    false,
			inputThoughtSignature:    "test_signature",
			expectedThoughtSignature: "",
		},
		{
			name:                     "默认行为：透传非空签名",
			stripThoughtSignature:    false,
			injectDummyThoughtSig:    false,
			inputThoughtSignature:    "test_signature",
			expectedThoughtSignature: "test_signature",
		},
		{
			name:                     "默认行为：完全透传空签名",
			stripThoughtSignature:    false,
			injectDummyThoughtSig:    false,
			inputThoughtSignature:    "",
			expectedThoughtSignature: "",
		},
		{
			name:                     "InjectDummyThoughtSignature=true 注入 dummy",
			stripThoughtSignature:    false,
			injectDummyThoughtSig:    true,
			inputThoughtSignature:    "",
			expectedThoughtSignature: types.DummyThoughtSignature,
		},
		{
			name:                     "StripThoughtSignature=true 优先于 InjectDummyThoughtSignature",
			stripThoughtSignature:    true,
			injectDummyThoughtSig:    true,
			inputThoughtSignature:    "test_signature",
			expectedThoughtSignature: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://test.example.com", ServiceType: "gemini"}, UpstreamReasoning: config.UpstreamReasoning{StripThoughtSignature: tt.stripThoughtSignature, InjectDummyThoughtSignature: tt.injectDummyThoughtSig}}

			geminiReq := &types.GeminiRequest{
				Contents: []types.GeminiContent{
					{
						Parts: []types.GeminiPart{
							{
								FunctionCall: &types.GeminiFunctionCall{
									Name:             "test_function",
									Args:             map[string]interface{}{"arg1": "value1"},
									ThoughtSignature: tt.inputThoughtSignature,
								},
							},
						},
					},
				},
			}

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)

			req, err := buildProviderRequest(c, upstream, upstream.BaseURL, "test-key", geminiReq, "gemini-2.0-flash", actionGenerateContent)
			require.NoError(t, err, "buildProviderRequest failed: %v", err)

			// 解析请求体
			var resultReq types.GeminiRequest
			require.NoError(t, json.NewDecoder(req.Body).Decode(&resultReq), "Failed to decode request body")

			// 验证 thought_signature
			require.False(t, len(resultReq.Contents) == 0 || len(resultReq.Contents[0].Parts) == 0, "Request body is empty")

			part := resultReq.Contents[0].Parts[0]
			require.False(t, part.FunctionCall == nil, "FunctionCall is nil")

			assert.False(t, part.FunctionCall.ThoughtSignature != tt.expectedThoughtSignature, "ThoughtSignature mismatch: got %q, want %q", part.FunctionCall.ThoughtSignature, tt.expectedThoughtSignature)

			// 验证原始请求未被修改（深拷贝机制）
			assert.False(t, geminiReq.Contents[0].Parts[0].FunctionCall.ThoughtSignature != tt.inputThoughtSignature, "Original request was modified: got %q, want %q", geminiReq.Contents[0].Parts[0].FunctionCall.ThoughtSignature, tt.inputThoughtSignature)
		})
	}
}

func TestBuildProviderRequest_InjectDummyThoughtSignature_PreservesThoughtSignatureAtPartLevel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://test.example.com", ServiceType: "gemini"}, UpstreamReasoning: config.UpstreamReasoning{StripThoughtSignature: false, InjectDummyThoughtSignature: true}}

	// 模拟 Gemini CLI：thoughtSignature 出现在 part 层级（而非 functionCall 内部）
	var geminiReq types.GeminiRequest
	require.NoError(t, json.Unmarshal([]byte(`{
  "contents": [
    {
      "parts": [
        {
          "functionCall": {
            "name": "run_shell_command",
            "args": { "command": "ls -R" }
          },
          "thoughtSignature": "sig_from_cli"
        }
      ]
    }
  ]
}`), &geminiReq), "Unmarshal 请求失败")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)

	req, err := buildProviderRequest(c, upstream, upstream.BaseURL, "test-key", &geminiReq, "gemini-2.0-flash", actionGenerateContent)
	require.NoError(t, err, "buildProviderRequest failed: %v", err)

	bodyBytes, err := io.ReadAll(req.Body)
	require.NoError(t, err, "读取请求体失败: %v", err)

	// 解析为通用 map，验证字段名格式（thought_signature vs thoughtSignature）
	var raw map[string]interface{}
	require.NoError(t, json.Unmarshal(bodyBytes, &raw), "解析请求体 JSON 失败")

	contents, ok := raw["contents"].([]interface{})
	if !ok || len(contents) != 1 {
		t.Fatalf("contents 解析失败: %T, len=%d", raw["contents"], len(contents))
	}
	content0, ok := contents[0].(map[string]interface{})
	if !ok {
		t.Fatalf("contents[0] 类型=%T, want=map[string]interface{}", contents[0])
	}
	parts, ok := content0["parts"].([]interface{})
	if !ok || len(parts) != 1 {
		t.Fatalf("parts 解析失败: %T, len=%d", content0["parts"], len(parts))
	}
	part0, ok := parts[0].(map[string]interface{})
	if !ok {
		t.Fatalf("parts[0] 类型=%T, want=map[string]interface{}", parts[0])
	}
	if v, exists := part0["thoughtSignature"]; !exists || v != "sig_from_cli" {
		t.Fatalf("part.thoughtSignature=%v, want=%v", v, "sig_from_cli")
	}
	if _, exists := part0["thought_signature"]; exists {
		t.Fatalf("不应在 part 层级输出 thought_signature: %v", part0)
	}

	fc, ok := part0["functionCall"].(map[string]interface{})
	if !ok {
		t.Fatalf("functionCall 类型=%T, want=map[string]interface{}", part0["functionCall"])
	}
	if _, exists := fc["thoughtSignature"]; exists {
		t.Fatalf("不应在 functionCall 内输出 thoughtSignature: %v", fc)
	}
	if _, exists := fc["thought_signature"]; exists {
		t.Fatalf("不应在 functionCall 内输出 thought_signature: %v", fc)
	}
}
