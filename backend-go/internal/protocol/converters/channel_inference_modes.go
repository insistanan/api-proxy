package converters

import (
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/contract"
)

const persistentPath = "reasoning.experimental.persistent"

// ApplyResponsesModes 在渠道扩展参数之后执行，保留历史和无关的推理选项。
func ApplyResponsesModes(body []byte, fast, persistent string) ([]byte, error) {
	editor, err := newChannelRequestEditor(body)
	if err != nil {
		return nil, err
	}
	switch fast {
	case "on":
		editor.editor.SetString("service_tier", "fast")
	case "off":
		// 显式选普通档，避免项目默认档位仍为 Fast。
		editor.editor.SetString("service_tier", "default")
	}
	if persistent == "on" || persistent == "off" {
		if err := setPersistentMode(editor, persistent == "on"); err != nil {
			return nil, err
		}
	}
	return editor.bytes()
}

// 跟随请求时只协调渠道明确覆盖的字段，不改写纯透传的客户端请求。
func reconcileExtraReasoning(editor *channelRequestEditor, params []conversion.ParsedExtraParam, hadPersistent bool) error {
	current := editor.get(persistentPath)
	if current.Type == gjson.Null {
		// 整体覆盖父对象或显式置空也会清除持续思考。
		if hadPersistent {
			return setClockTool(editor, false)
		}
		return nil
	}
	var effort, persistent bool
	for _, item := range params {
		switch item.Key {
		case "reasoning.effort", "reasoning_effort":
			effort = effort || item.Value != nil
		case "reasoning":
			effort = editor.get("reasoning.effort").Type != gjson.Null
			persistent = true
		case "reasoning.experimental", persistentPath:
			persistent = true
		default:
			if strings.HasPrefix(item.Key, persistentPath+".") {
				persistent = true
			}
		}
	}
	if effort && persistent {
		return &conversion.OptionsError{Message: "Responses 扩展参数不能同时指定持续思考和固定思考强度"}
	}
	if effort {
		return setPersistentMode(editor, false)
	}
	if persistent {
		if !current.IsObject() {
			return &conversion.OptionsError{Message: "Responses 扩展参数中的持续思考配置必须是对象"}
		}
		if err := removeFixedEffort(editor); err != nil {
			return err
		}
		return setClockTool(editor, true)
	}
	return nil
}

func removeFixedEffort(editor *channelRequestEditor) error {
	if err := editor.delete("reasoning.effort"); err != nil {
		return err
	}
	return editor.delete("reasoning_effort")
}

func setPersistentMode(editor *channelRequestEditor, enabled bool) error {
	for _, key := range []string{"reasoning", "reasoning.experimental", persistentPath} {
		if value := editor.get(key); value.Type != gjson.Null && !value.IsObject() {
			return contract.Invalid("持续思考模式要求 %s 为对象", key)
		}
	}
	if enabled {
		if err := removeFixedEffort(editor); err != nil {
			return err
		}
		if err := editor.set(persistentPath+".deadline", "24h"); err != nil {
			return err
		}
	} else {
		for _, key := range []string{"reasoning.effort", "reasoning_effort"} {
			if editor.get(key).String() == "persistent" {
				if err := editor.delete(key); err != nil {
					return err
				}
			}
		}
		if err := editor.delete(persistentPath); err != nil {
			return err
		}
		for _, key := range []string{"reasoning.experimental", "reasoning"} {
			if value := editor.get(key); value.IsObject() && isEmptyJSONObject(value) {
				if err := editor.delete(key); err != nil {
					return err
				}
			}
		}
	}
	return setClockTool(editor, enabled)
}

// 只处理托管 clock，保留同名 function、工具顺序以及 schema 的原始数字精度。
func setClockTool(editor *channelRequestEditor, enabled bool) error {
	tools := editor.field("tools")
	if tools.Type != gjson.Null && !tools.IsArray() {
		return contract.Invalid("持续思考模式要求 tools 为数组")
	}
	var kept []string
	clocks := 0
	if tools.IsArray() {
		tools.ForEach(func(_, tool gjson.Result) bool {
			if tool.Get("type").String() == "clock" {
				clocks++
				if !enabled || clocks > 1 {
					return true
				}
			}
			kept = append(kept, tool.Raw)
			return true
		})
	}
	if enabled && clocks == 0 {
		kept = append(kept, `{"type":"clock"}`)
	} else if (enabled && clocks == 1) || (!enabled && clocks == 0) {
		return nil
	}
	editor.editor.SetRaw("tools", []byte("["+strings.Join(kept, ",")+"]"))
	return nil
}
