package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"

	"github.com/stretchr/testify/require"
)

// 测试用内置清单种子：模拟 `codex debug models` 的输出条目（含指令模板）。
const testBuiltinEntrySol = `{"slug":"gpt-5.6-sol","display_name":"GPT-5.6-Sol","context_window":400000,"max_context_window":400000,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low","description":"l"},{"effort":"high","description":"h"},{"effort":"max","description":"m"}],"visibility":"list","priority":1,"supports_search_tool":true,"model_messages":{"instructions_template":"You are Codex."}}`

const testBuiltinEntryAstra = `{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","context_window":400000,"max_context_window":400000,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low","description":"l"},{"effort":"high","description":"h"},{"effort":"persistent","description":"Keep working"}],"additional_speed_tiers":["fast"],"service_tiers":[{"id":"priority","name":"Fast","description":"Fast mode"}],"experimental_supported_tools":["clock"],"visibility":"list","priority":0,"model_messages":{"instructions_template":"You are Astra.","persistent_instructions":"Keep working until done.","persistent_turn_budget":"Turn budget."}}`

const testBuiltinEntry55 = `{"slug":"gpt-5.5","display_name":"GPT-5.5","context_window":400000,"max_context_window":400000,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low","description":"l"},{"effort":"high","description":"h"}],"visibility":"list","priority":5,"model_messages":{"instructions_template":"You are GPT-5.5."}}`

// testCodexBuiltinCatalog 直接构造内置清单（单测用，不经过 fetch）。
func testCodexBuiltinCatalog(t *testing.T, rawEntries ...string) *codexBuiltinCatalog {
	t.Helper()
	catalog := &codexBuiltinCatalog{index: map[string]json.RawMessage{}}
	for _, raw := range rawEntries {
		var meta codexModelEntryMeta
		require.NoError(t, json.Unmarshal([]byte(raw), &meta), "内置清单种子条目无效")
		catalog.entries = append(catalog.entries, json.RawMessage(raw))
		catalog.index[meta.Slug] = json.RawMessage(raw)
	}
	return catalog
}

// stubCodexBuiltinCatalog 替换 fetch 变量并重置缓存，供服务层测试注入；结束后还原。
func stubCodexBuiltinCatalog(t *testing.T, rawEntries ...string) {
	t.Helper()
	original := fetchCodexBuiltinCatalog
	fetchCodexBuiltinCatalog = func(ctx context.Context) (*codexBuiltinCatalog, error) {
		if len(rawEntries) == 0 {
			return nil, fmt.Errorf("codex 命令不可用（测试桩）")
		}
		return testCodexBuiltinCatalog(t, rawEntries...), nil
	}
	resetCodexBuiltinCacheForTest()
	t.Cleanup(func() {
		fetchCodexBuiltinCatalog = original
		resetCodexBuiltinCacheForTest()
	})
}

func resetCodexBuiltinCacheForTest() {
	codexBuiltinMu.Lock()
	codexBuiltinCache = nil
	codexBuiltinAt = time.Time{}
	codexBuiltinMu.Unlock()
}

func saveCodexModelForTest(t *testing.T, payload map[string]any) error {
	t.Helper()
	if _, provided := payload["revision"]; !provided {
		configPath, _, modelsPath, err := resolveCodexPaths()
		require.NoError(t, err)
		config, err := filetxn.Read(configPath)
		require.NoError(t, err)
		models, err := filetxn.Read(modelsPath)
		require.NoError(t, err)
		payload["revision"] = filetxn.RevisionSet(config, models)
	}
	encoded, err := json.Marshal(payload)
	require.NoError(t, err, "构造服务参数失败: %v", err)
	var req SaveCodexModelCatalogRequest
	require.NoError(t, json.Unmarshal(encoded, &req), "解析服务参数失败")
	result, err := SaveCodexModelCatalog(context.Background(), req)
	require.False(t, err == nil && !result.Success, "保存成功时必须返回成功标记")
	return err
}

func TestSaveCodexModelCatalogService(t *testing.T) {
	t.Run("upsert 新模型并写入 models.json", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":        "upsert",
			"slug":          "my-model",
			"displayName":   "My Model",
			"contextWindow": 128000,
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "models.json"))
		require.NoError(t, err, "models.json 未写入: %v", err)
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(raw, &doc), "models.json 不是合法 JSON")
		require.False(t, len(doc.Models) != 2, "应包含内置条目与新模型: %d", len(doc.Models))
		bySlug := map[string]map[string]any{}
		for _, model := range doc.Models {
			bySlug[model["slug"].(string)] = model
		}
		if _, ok := bySlug["gpt-5.6-sol"]; !ok {
			t.Fatalf("内置条目未并入: %v", bySlug)
		}
		mine := bySlug["my-model"]
		require.False(t, mine["display_name"] != "My Model", "slug 错误: %v", mine)
		messages := mine["model_messages"].(map[string]any)
		require.False(t, messages["instructions_template"] != "You are Codex.", "新条目应从内置清单复制指令: %v", messages)
	})

	t.Run("setDefault 写入根级模型字段且保留 provider 配置", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		configSeed := "# codex config\nmodel_provider = \"ggb\"\n\n[model_providers.ggb]\nname = \"ggb\"\nbase_url = \"http://localhost:9996/v1\"\n"
		require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(configSeed), 0600), "写入种子配置失败")
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":                "upsert",
			"slug":                  "my-ds",
			"supportsImage":         true,
			"contextWindow":         1048576,
			"defaultReasoningLevel": "high",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		saveErr = saveCodexModelForTest(t, map[string]any{
			"action":          "setDefault",
			"slug":            "my-ds",
			"reasoningEffort": "high",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
		require.NoError(t, err, "读取 config.toml 失败: %v", err)
		updated := string(raw)
		for _, want := range []string{
			"model = 'my-ds'",
			"model_catalog_json = '" + filepath.Join(home, "models.json") + "'",
			"model_reasoning_effort = 'high'",
			"# codex config",
			"model_provider = \"ggb\"",
			"base_url = \"http://localhost:9996/v1\"",
		} {
			require.True(t, strings.Contains(updated, want), "config.toml 缺少 %q:\n%s", want, updated)
		}
	})

	t.Run("setDefault 内置模型且目录非空时并入内置条目", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		// seed 一个只有自定义条目、缺内置条目的旧版 catalog。
		seed := `{"models":[{"slug":"my-ds","display_name":"my-ds","input_modalities":["text"],"context_window":64000,"max_context_window":64000,"supported_reasoning_levels":[{"effort":"low","description":""},{"effort":"high","description":""}],"model_messages":{"instructions_template":"Custom."}}]}`
		require.NoError(t, os.WriteFile(filepath.Join(home, "models.json"), []byte(seed), 0600), "写入种子文件失败")
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":          "setDefault",
			"slug":            "gpt-5.6-sol",
			"reasoningEffort": "high",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "models.json"))
		require.NoError(t, err, "读取 models.json 失败: %v", err)
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(raw, &doc), "models.json 不是合法 JSON")
		slugs := map[string]bool{}
		for _, model := range doc.Models {
			slugs[model["slug"].(string)] = true
		}
		require.False(t, !slugs["gpt-5.6-sol"] || !slugs["my-ds"], "内置条目应并入且保留自定义条目: %v", slugs)
		configRaw, err := os.ReadFile(filepath.Join(home, "config.toml"))
		require.NoError(t, err, "读取 config.toml 失败: %v", err)
		require.True(t, strings.Contains(string(configRaw), "model = 'gpt-5.6-sol'"), "model 键未更新:\n%s", configRaw)
		require.True(t, strings.Contains(string(configRaw), "model_catalog_json = '"+filepath.Join(home, "models.json")+"'"), "非空目录应写 model_catalog_json:\n%s", configRaw)
	})

	t.Run("setDefault 内置模型且目录为空时不启用 catalog", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action": "setDefault",
			"slug":   "gpt-5.6-sol",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		if _, err := os.Stat(filepath.Join(home, "models.json")); !os.IsNotExist(err) {
			t.Fatalf("空目录不应创建 models.json: %v", err)
		}
		configRaw, err := os.ReadFile(filepath.Join(home, "config.toml"))
		require.NoError(t, err, "读取 config.toml 失败: %v", err)
		updated := string(configRaw)
		require.True(t, strings.Contains(updated, "model = 'gpt-5.6-sol'"), "model 键未写入:\n%s", updated)
		require.False(t, strings.Contains(updated, "model_catalog_json"), "不应写 model_catalog_json:\n%s", updated)
	})

	t.Run("clearReasoningEffort 移除推理档位", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		require.NoError(t, performCodexUpsertAndDefault(t), "准备阶段失败")
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":               "setDefault",
			"slug":                 "my-ds",
			"clearReasoningEffort": true,
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
		require.NoError(t, err, "读取 config.toml 失败: %v", err)
		require.False(t, strings.Contains(string(raw), "model_reasoning_effort"), "推理档位应被移除:\n%s", raw)
		require.True(t, strings.Contains(string(raw), "model = 'my-ds'"), "model 字段应保留:\n%s", raw)
	})

	t.Run("delete 移除条目且删除不存在的模型报错", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":        "upsert",
			"slug":          "my-model",
			"contextWindow": 128000,
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		saveErr = saveCodexModelForTest(t, map[string]any{
			"action": "delete",
			"slug":   "my-model",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "models.json"))
		require.NoError(t, err, "读取 models.json 失败: %v", err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(raw, &doc), "models.json 不是合法 JSON")
		// 剩余的内置条目不会被 delete 清掉。
		if models := doc["models"].([]any); len(models) != 1 {
			t.Fatalf("内置条目应保留: %v", models)
		}

		saveErr = saveCodexModelForTest(t, map[string]any{
			"action": "delete",
			"slug":   "not-exist",
		})
		var inputErr CodexUserInputError
		require.True(t, errors.As(saveErr, &inputErr), "应返回输入错误，实际为: %v", saveErr)
	})

	t.Run("delete 删空目录并清除默认模型时回退 config 键", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		// seed 只有自定义条目的 catalog 与指向它的 config，模拟旧版功能留下的状态。
		seed := `{"models":[{"slug":"my-ds","display_name":"my-ds","input_modalities":["text"],"context_window":64000,"max_context_window":64000,"supported_reasoning_levels":[{"effort":"low","description":""},{"effort":"high","description":""}],"model_messages":{"instructions_template":"Custom."}}]}`
		require.NoError(t, os.WriteFile(filepath.Join(home, "models.json"), []byte(seed), 0600), "写入种子文件失败")
		configSeed := "model = 'my-ds'\nmodel_catalog_json = '" + filepath.Join(home, "models.json") + "'\nmodel_reasoning_effort = 'high'\n"
		require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(configSeed), 0600), "写入种子配置失败")
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action": "delete",
			"slug":   "my-ds",
		})
		require.NoError(t, saveErr, "保存失败: %v", saveErr)
		raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
		require.NoError(t, err, "读取 config.toml 失败: %v", err)
		updated := string(raw)
		for _, key := range []string{"model_catalog_json", "model_reasoning_effort"} {
			require.False(t, strings.Contains(updated, key), "删除唯一自定义条目后 %q 应被清除:\n%s", key, updated)
		}
		require.False(t, strings.Contains(updated, "model = "), "被删模型是默认模型时 model 键应被清除:\n%s", updated)
		modelsRaw, err := os.ReadFile(filepath.Join(home, "models.json"))
		require.NoError(t, err, "读取 models.json 失败: %v", err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(modelsRaw, &doc), "models.json 不是合法 JSON")
		if models := doc["models"].([]any); len(models) != 0 {
			t.Fatalf("条目应已删空: %v", models)
		}
	})

	t.Run("获取内置清单失败时 upsert 报错", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t) // 无种子条目 = fetch 失败
		saveErr := saveCodexModelForTest(t, map[string]any{
			"action":        "upsert",
			"template":      "generic",
			"slug":          "my-model",
			"contextWindow": 128000,
		})
		require.False(t, saveErr == nil || !strings.Contains(saveErr.Error(), "获取 Codex 内置模型清单失败"), "应明确返回内置清单读取错误，实际为: %v", saveErr)
	})

	t.Run("非法请求被拒绝", func(t *testing.T) {
		t.Setenv("CODEX_HOME", t.TempDir())
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		tests := []struct {
			name string
			body map[string]any
		}{
			{name: "未知 action", body: map[string]any{"action": "hack", "slug": "x"}},
			{name: "slug 为空", body: map[string]any{"action": "delete", "slug": "  "}},
			{name: "slug 含非法字符", body: map[string]any{"action": "delete", "slug": "bad slug"}},
			{name: "上下文窗口越界", body: map[string]any{"action": "upsert", "slug": "x", "contextWindow": 0}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				saveErr := saveCodexModelForTest(t, tt.body)
				var inputErr CodexUserInputError
				require.True(t, errors.As(saveErr, &inputErr), "应返回输入错误，实际为: %v", saveErr)
			})
		}
	})

	t.Run("upsert 与 setDefault 支持 Fast 与 Persistent 模式", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol, testBuiltinEntryAstra)

		require.NoError(t, saveCodexModelForTest(t, map[string]any{
			"action":             "upsert",
			"slug":               "grok-4.7",
			"displayName":        "Grok 4.7",
			"contextWindow":      200000,
			"supportsFast":       true,
			"supportsPersistent": true,
		}))

		require.NoError(t, saveCodexModelForTest(t, map[string]any{
			"action":          "setDefault",
			"slug":            "grok-4.7",
			"reasoningEffort": "persistent",
			"serviceTier":     "fast",
		}))

		view, err := GetCodexSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, "grok-4.7", view.Model)
		require.Equal(t, "persistent", view.ModelReasoningEffort)
		require.Equal(t, "fast", view.ServiceTier)

		var custom *CodexModelView
		for i := range view.CatalogModels {
			if view.CatalogModels[i].Slug == "grok-4.7" {
				custom = &view.CatalogModels[i]
				break
			}
		}
		require.NotNil(t, custom)
		require.True(t, custom.SupportsFast)
		require.True(t, custom.SupportsPersistent)
		require.Contains(t, custom.ReasoningLevels, "persistent")

		rawModels, err := os.ReadFile(filepath.Join(home, "models.json"))
		require.NoError(t, err)
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(rawModels, &doc))
		var entry map[string]any
		for _, item := range doc.Models {
			if item["slug"] == "grok-4.7" {
				entry = item
				break
			}
		}
		require.NotNil(t, entry)
		messages := entry["model_messages"].(map[string]any)
		require.Equal(t, "Keep working until done.", messages["persistent_instructions"])
		require.Equal(t, "Turn budget.", messages["persistent_turn_budget"])
		require.Contains(t, entry["experimental_supported_tools"], "clock")
		require.Contains(t, entry["additional_speed_tiers"], "fast")

		// 关闭 Fast 与 Persistent 时应移除对应根键
		require.NoError(t, saveCodexModelForTest(t, map[string]any{
			"action":               "setDefault",
			"slug":                 "grok-4.7",
			"clearReasoningEffort": true,
			"clearServiceTier":     true,
		}))
		view, err = GetCodexSettings(context.Background())
		require.NoError(t, err)
		require.Empty(t, view.ModelReasoningEffort)
		require.Empty(t, view.ServiceTier)
	})

	t.Run("setDefault 开启 Fast/Persistent 时自动为尚未开启的自定义模型补齐能力", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol, testBuiltinEntryAstra)

		require.NoError(t, saveCodexModelForTest(t, map[string]any{
			"action":        "upsert",
			"slug":          "grok-basic",
			"contextWindow": 200000,
		}))
		require.NoError(t, saveCodexModelForTest(t, map[string]any{
			"action":          "setDefault",
			"slug":            "grok-basic",
			"reasoningEffort": "persistent",
			"serviceTier":     "fast",
		}))

		view, err := GetCodexSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, "persistent", view.ModelReasoningEffort)
		require.Equal(t, "fast", view.ServiceTier)
		var custom *CodexModelView
		for i := range view.CatalogModels {
			if view.CatalogModels[i].Slug == "grok-basic" {
				custom = &view.CatalogModels[i]
				break
			}
		}
		require.NotNil(t, custom)
		require.True(t, custom.SupportsFast)
		require.True(t, custom.SupportsPersistent)
	})
}

func performCodexUpsertAndDefault(t *testing.T) error {
	t.Helper()
	saveErr := saveCodexModelForTest(t, map[string]any{
		"action":        "upsert",
		"slug":          "my-ds",
		"contextWindow": 128000,
	})
	if saveErr != nil {
		return fmt.Errorf("upsert 失败: %w", saveErr)
	}
	saveErr = saveCodexModelForTest(t, map[string]any{
		"action":          "setDefault",
		"slug":            "my-ds",
		"reasoningEffort": "high",
	})
	if saveErr != nil {
		return fmt.Errorf("setDefault 失败: %w", saveErr)
	}
	return nil
}

func TestGetCodexSettingsWithCatalog(t *testing.T) {
	t.Run("返回模型目录、内置清单与 builtin 标记", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol, testBuiltinEntry55)
		modelsPath := filepath.Join(home, "models.json")
		seed := `{"models":[{"slug":"my-ds","display_name":"My DS","input_modalities":["text","image"],"context_window":1048576,"max_context_window":1048576,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low","description":"a"},{"effort":"high","description":"b"}]},{"slug":"gpt-5.5","display_name":"GPT-5.5","input_modalities":["text"],"context_window":400000,"max_context_window":400000,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low","description":"a"}]}]}`
		require.NoError(t, os.WriteFile(modelsPath, []byte(seed), 0600), "写入种子文件失败")
		require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = 'my-ds'\nmodel_reasoning_effort = \"high\"\n"), 0600), "写入种子配置失败")

		response, err := GetCodexSettings(context.Background())
		require.NoError(t, err, "读取设置失败: %v", err)
		require.False(t, !response.ModelsExists || response.Model != "my-ds" || response.ModelReasoningEffort != "high", "根级模型字段错误: %+v", response)
		require.False(t, len(response.CatalogModels) != 2, "模型条目数量错误: %d", len(response.CatalogModels))
		model := response.CatalogModels[0]
		require.False(t, model.Slug != "gpt-5.5" || !model.Builtin, "内置复制品应带 builtin 标记: %+v", model)
		custom := response.CatalogModels[1]
		require.False(t, custom.Slug != "my-ds" || custom.Builtin || !custom.SupportsImage || custom.ContextWindow != 1048576, "自定义条目视图错误: %+v", custom)
		require.Falsef(t, len(custom.ReasoningLevels) != 2 || custom.ReasoningLevels[0] != "low", "推理档位视图错误: %+v", custom.ReasoningLevels)
		if len(response.BuiltinModels) != 2 || response.BuiltinError != "" {
			t.Fatalf("内置清单视图错误: %d %q", len(response.BuiltinModels), response.BuiltinError)
		}
		require.False(t, !response.BuiltinModels[0].Builtin || response.BuiltinModels[0].Visibility != "list", "内置清单视图字段错误: %+v", response.BuiltinModels[0])
	})

	t.Run("models.json 损坏时通过 modelsError 透出", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t, testBuiltinEntrySol)
		require.NoError(t, os.WriteFile(filepath.Join(home, "models.json"), []byte("{invalid"), 0600), "写入损坏文件失败")
		response, err := GetCodexSettings(context.Background())
		require.NoError(t, err, "读取设置失败: %v", err)
		require.False(t, response.ModelsError == "", "应包含 modelsError")
		require.Falsef(t, len(response.CatalogModels) != 0, "损坏时应返回空模型列表: %v", response.CatalogModels)
	})

	t.Run("内置清单获取失败时通过 builtinError 透出且不阻断", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", home)
		stubCodexBuiltinCatalog(t) // 无种子条目 = fetch 失败
		require.NoError(t, os.WriteFile(filepath.Join(home, "models.json"), []byte(`{"models":[{"slug":"my-ds","display_name":"My DS","input_modalities":["text"],"context_window":1048576,"max_context_window":1048576,"supported_reasoning_levels":[]}],"models_note":"x"}`), 0600), "写入种子文件失败")
		response, err := GetCodexSettings(context.Background())
		require.NoError(t, err, "读取设置失败: %v", err)
		require.False(t, response.BuiltinError == "", "应包含 builtinError")
		require.Falsef(t, len(response.BuiltinModels) != 0, "获取失败时应返回空内置清单: %v", response.BuiltinModels)
		require.Falsef(t, len(response.CatalogModels) != 1 || response.CatalogModels[0].Builtin, "catalog 条目应正常返回且 builtin 标记为 false: %+v", response.CatalogModels)
	})
}
