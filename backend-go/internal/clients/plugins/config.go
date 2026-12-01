package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func configuration(agent, name string) (string, []byte, error) {
	root, err := agentpaths.Root(agent)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(root, name)
	raw, err := filetxn.Read(path)
	return path, raw, err
}

func toggleCodex(action Action) (Outcome, error) {
	path, raw, err := configuration("codex", "config.toml")
	if err != nil {
		return Outcome{}, err
	}
	if action.Revision != "" {
		if err := filetxn.CheckRevision(action.Revision, raw); err != nil {
			return Outcome{}, err
		}
	}
	var parsed map[string]any
	if err := toml.Unmarshal(raw, &parsed); err != nil {
		return Outcome{}, err
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	// 保留 TOML 原文，只修改专属表；特殊内联表显式拒绝，避免重写整份配置。
	header := "[plugins." + strconv.Quote(action.ID) + "]"
	literalHeader := "[plugins.'" + action.ID + "']"
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	start, end := -1, len(lines)
	for index, line := range lines {
		trimmed := strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if trimmed == header || trimmed == literalHeader {
			start = index
			continue
		}
		if start >= 0 && index > start && strings.HasPrefix(trimmed, "[") {
			end = index
			break
		}
	}
	value := "enabled = " + strconv.FormatBool(action.Enabled)
	if start < 0 {
		lines = append(lines, "", header, value)
	} else {
		found := false
		pattern := regexp.MustCompile(`^\s*enabled\s*=`)
		for index := start + 1; index < end; index++ {
			if pattern.MatchString(lines[index]) {
				lines[index] = value
				found = true
				break
			}
		}
		if !found {
			lines = append(lines[:end], append([]string{value}, lines[end:]...)...)
		}
	}
	next := []byte(strings.Join(lines, "\n"))
	var actual map[string]any
	if err := toml.Unmarshal(next, &actual); err != nil {
		return Outcome{}, fmt.Errorf("无法无损修改插件表，请检查 config.toml: %w", err)
	}
	plugins, ok := parsed["plugins"].(map[string]any)
	if !ok {
		if parsed["plugins"] != nil {
			return Outcome{}, fmt.Errorf("plugins 不是 TOML 表")
		}
		plugins = map[string]any{}
		parsed["plugins"] = plugins
	}
	entry, ok := plugins[action.ID].(map[string]any)
	if !ok {
		if plugins[action.ID] != nil {
			return Outcome{}, fmt.Errorf("插件配置不是 TOML 表")
		}
		entry = map[string]any{}
		plugins[action.ID] = entry
	}
	entry["enabled"] = action.Enabled
	expectedJSON, err := json.Marshal(parsed)
	if err != nil {
		return Outcome{}, err
	}
	actualJSON, err := json.Marshal(actual)
	if err != nil {
		return Outcome{}, err
	}
	if !bytes.Equal(expectedJSON, actualJSON) {
		return Outcome{}, fmt.Errorf("无法证明 TOML 补丁只改变目标插件，操作已停止")
	}
	err = filetxn.Commit(filetxn.Change{Path: path, Previous: raw, Next: next})
	return Outcome{Message: "插件选择已保存，新会话中生效", Committed: err == nil || filetxn.Committed(err)}, err
}

func jsonObject(raw []byte) (gjson.Result, error) {
	if raw == nil {
		return gjson.Parse("{}"), nil
	}
	if !gjson.ValidBytes(raw) || !gjson.ParseBytes(raw).IsObject() {
		return gjson.Result{}, fmt.Errorf("配置必须是有效 JSON 对象")
	}
	return gjson.ParseBytes(raw), nil
}

func jsonPath(keys ...string) string {
	escaped := make([]string, len(keys))
	for index, key := range keys {
		escaped[index] = strings.NewReplacer("\\", "\\\\", ".", "\\.", ":", "\\:", "*", "\\*", "?", "\\?").Replace(key)
	}
	return strings.Join(escaped, ".")
}

func setJSON(raw []byte, path string, value any) ([]byte, error) {
	if raw == nil {
		raw = []byte("{}\n")
	}
	return sjson.SetBytes(raw, path, value)
}
