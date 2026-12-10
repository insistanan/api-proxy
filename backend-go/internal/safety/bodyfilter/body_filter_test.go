package bodyfilter

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilterPrivateParams(t *testing.T) {
	t.Run("filters top level and nested private params", func(t *testing.T) {
		input := `{
			"model": "claude-3-7-sonnet-20250219",
			"_internal_id": "abc-123",
			"_debug_mode": true,
			"messages": [
				{
					"role": "user",
					"content": "hello",
					"_trace": "token-1"
				}
			],
			"metadata": {
				"user_id": "usr_99",
				"_secret_flag": "hide_me"
			}
		}`

		filtered, modified, removedKeys := FilterPrivateParams([]byte(input))
		require.True(t, modified, "expected modified = true")
		require.False(t, len(removedKeys) != 4, "expected 4 removed keys, got %d: %v", len(removedKeys), removedKeys)

		var result map[string]interface{}
		require.NoError(t, json.Unmarshal(filtered, &result), "unmarshal filtered json failed")

		if _, has := result["_internal_id"]; has {
			t.Errorf("_internal_id should be removed")
		}
		if _, has := result["_debug_mode"]; has {
			t.Errorf("_debug_mode should be removed")
		}
		assert.False(t, result["model"] != "claude-3-7-sonnet-20250219", "model should be preserved")

		msgs := result["messages"].([]interface{})
		msg0 := msgs[0].(map[string]interface{})
		if _, has := msg0["_trace"]; has {
			t.Errorf("_trace in message should be removed")
		}

		meta := result["metadata"].(map[string]interface{})
		if _, has := meta["_secret_flag"]; has {
			t.Errorf("_secret_flag should be removed")
		}
		assert.False(t, meta["user_id"] != "usr_99", "user_id should be preserved")
	})

	t.Run("preserves json schema properties named with leading underscore", func(t *testing.T) {
		input := `{
			"model": "gpt-4o",
			"_private_req": "remove",
			"tools": [
				{
					"type": "function",
					"function": {
						"name": "query_db",
						"parameters": {
							"type": "object",
							"properties": {
								"_id": {
									"type": "string",
									"description": "MongoDB ObjectID"
								},
								"_rev": {
									"type": "string"
								}
							}
						}
					}
				}
			]
		}`

		filtered, modified, removedKeys := FilterPrivateParams([]byte(input))
		require.True(t, modified, "expected modified = true")
		require.False(t, len(removedKeys) != 1 || removedKeys[0] != "_private_req", "expected only _private_req removed, got: %v", removedKeys)

		var result map[string]interface{}
		require.NoError(t, json.Unmarshal(filtered, &result), "unmarshal filtered json failed")

		assert.False(t, !strings.Contains(string(filtered), `"_id"`) || !strings.Contains(string(filtered), `"_rev"`), "JSON Schema properties _id and _rev should be preserved")
	})

	t.Run("supports whitelist", func(t *testing.T) {
		input := `{
			"model": "claude-3-7-sonnet-20250219",
			"_metadata": {"keep": true},
			"_forbidden": "kill"
		}`

		filtered, modified, removedKeys := FilterPrivateParamsWithWhitelist([]byte(input), []string{"_metadata"})
		require.True(t, modified, "expected modified = true")
		require.False(t, len(removedKeys) != 1 || removedKeys[0] != "_forbidden", "expected only _forbidden removed, got: %v", removedKeys)
		assert.False(t, !strings.Contains(string(filtered), `"_metadata"`), "whitelisted _metadata should be preserved")
	})
}

func TestFilterPrivateParamsPreservesSchemaNamesAndOriginalBytes(t *testing.T) {
	input := []byte(`{"tools":[{"parameters":{"$defs":{"_record":{"type":"object","_internal":true,"properties":{"_id":{"type":"string","_debug":true}}}}}}],"_debug":true,"value":9007199254740993}`)
	original := string(input)
	filtered, modified, removed := FilterPrivateParams(input)
	require.False(t, !modified || len(removed) != 3, "应删除三处私有字段: modified=%t removed=%v", modified, removed)
	require.False(t, string(input) != original, "过滤不能修改调用方的原始请求字节")
	text := string(filtered)
	require.False(t, !strings.Contains(text, `"_record"`) || !strings.Contains(text, `"_id"`) ||
		!strings.Contains(text, "9007199254740993") || strings.Contains(text, `"_debug"`) ||
		strings.Contains(text, `"_internal"`), "过滤破坏了 schema 名称或数字精度: %s", text)
	unchanged := []byte(`{"messages":[{"content":"原样保留"}]}`)
	result, modified, _ := FilterPrivateParams(unchanged)
	require.False(t, modified || len(result) == 0 || &result[0] != &unchanged[0], "无私有字段时应复用原始请求字节")
}
