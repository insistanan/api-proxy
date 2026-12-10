package mcpsync

import (
	"fmt"
	"maps"
	"reflect"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// codexAdapter 写入 Codex 的 config.toml（$CODEX_HOME/config.toml，默认 ~/.codex/config.toml）中的 [mcp_servers.<name>] 表。
//
// 不做 TOML 解析后整体重序列化：那会丢失用户的注释与排版。改为文本级补丁：
// 删除托管名称对应的表（[mcp_servers.<name>] 及其子表 .env、.http_headers 等），再在末尾追加生成的表。
// 生成内容的字符串使用 JSON 转义（JSON 字符串是合法的 TOML 基本字符串），键名统一加引号。
// 补丁结果必须能被 TOML 解析，否则不写入。
type codexAdapter struct {
	path func() (string, error)
}

// NewCodexAdapter 创建 Codex 适配器。path 由调用方解析 config.toml 路径。
func NewCodexAdapter(path func() (string, error)) Adapter {
	return codexAdapter{path: path}
}

func (codexAdapter) Key() AgentKey { return AgentCodex }

func (codexAdapter) Name() string { return "Codex" }

func (a codexAdapter) Path() (string, error) { return a.path() }

func (codexAdapter) Read(current []byte) ([]DetectedServer, error) {
	root, err := decodeCodexConfig(current)
	if err != nil {
		return nil, err
	}
	return readEntries(root, "mcp_servers", AgentCodex)
}

func (codexAdapter) Render(current []byte, desired map[string]Server, managed map[string]struct{}) ([]byte, bool, error) {
	root, err := decodeCodexConfig(current)
	if err != nil {
		return nil, false, err
	}
	entries, err := objectField(root, "mcp_servers")
	if err != nil {
		return nil, false, err
	}
	// 未改动的条目保持原始文本；需要更新时仅合并统一模型字段，保留客户端附加设置。
	expectedEntries := maps.Clone(entries)
	if expectedEntries == nil {
		expectedEntries = map[string]any{}
	}
	patches := make(map[string]struct{})
	var blocks []string
	for _, name := range sortedKeys(managed) {
		server, wanted := desired[name]
		currentEntry, exists := entries[name]
		if !wanted {
			if exists {
				patches[name] = struct{}{}
				delete(expectedEntries, name)
			}
			continue
		}
		entry, _ := currentEntry.(map[string]any)
		if existing, enabled, err := decodeEntry(name, entry, AgentCodex); err == nil && enabled && sameConfig(existing, server) {
			continue
		}
		merged := mergeEntry(entry, server, AgentCodex, codexEntry)
		block, err := codexEntryBlock(name, merged)
		if err != nil {
			return nil, false, err
		}
		blocks = append(blocks, block)
		expectedEntries[name] = merged
		patches[name] = struct{}{}
	}
	if len(patches) == 0 {
		return current, false, nil
	}
	return patchCodexEntries(current, root, expectedEntries, patches, blocks)
}

// patchCodexEntries 只替换指定表，并校验其它配置的解析结果没有变化。
func patchCodexEntries(current []byte, root, expectedEntries map[string]any, patches map[string]struct{}, blocks []string) ([]byte, bool, error) {
	eol := "\n"
	if strings.Contains(string(current), "\r\n") {
		eol = "\r\n"
	}

	var kept []string
	skipping := false
	for line := range strings.SplitSeq(string(current), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if keys, isHeader := parseTOMLHeader(line); isHeader {
			skipping = isManagedCodexTable(keys, patches)
		}
		if !skipping {
			kept = append(kept, line)
		}
	}

	for index, block := range blocks {
		blocks[index] = strings.ReplaceAll(block, "\n", eol)
	}

	var parts []string
	if body := strings.TrimRight(strings.Join(kept, eol), " \t\r\n"); body != "" {
		parts = append(parts, body)
	}
	parts = append(parts, blocks...)
	next := ""
	if len(parts) > 0 {
		next = strings.Join(parts, eol+eol) + eol
	}

	if next == string(current) {
		return current, false, nil
	}
	var validated map[string]any
	if err := toml.Unmarshal([]byte(next), &validated); err != nil {
		return nil, false, fmt.Errorf("生成的 config.toml 无法解析，已取消写入: %w", err)
	}
	if validated == nil {
		validated = map[string]any{}
	}
	expected := maps.Clone(root)
	if expected == nil {
		expected = map[string]any{}
	}
	if len(expectedEntries) > 0 {
		expected["mcp_servers"] = expectedEntries
	}
	if actualEntries, ok := validated["mcp_servers"].(map[string]any); ok && len(actualEntries) == 0 && len(expectedEntries) == 0 {
		delete(validated, "mcp_servers")
		delete(expected, "mcp_servers")
	} else if len(expectedEntries) == 0 {
		delete(expected, "mcp_servers")
	}
	if !reflect.DeepEqual(expected, validated) {
		return nil, false, fmt.Errorf("config.toml 补丁会改变预期之外的配置，已取消写入")
	}
	return []byte(next), true, nil
}

// isManagedCodexTable 判断表头路径是否属于某个托管 MCP 名称：[mcp_servers.<name>] 或其子表。
func isManagedCodexTable(keys []string, managed map[string]struct{}) bool {
	if len(keys) < 2 || keys[0] != "mcp_servers" {
		return false
	}
	_, ok := managed[keys[1]]
	return ok
}

// codexEntry 使用与 JSON 适配器相同的连接投影，TOML 转义和序列化统一交给编码器。
func codexEntry(server Server) map[string]any {
	entry := claudeEntry(server)
	delete(entry, "type")
	if headers, exists := entry["headers"]; exists {
		entry["http_headers"] = headers
		delete(entry, "headers")
	}
	return entry
}

func decodeCodexConfig(raw []byte) (map[string]any, error) {
	root := map[string]any{}
	if err := toml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("解析 config.toml 失败: %w", err)
	}
	return root, nil
}

func encodeCodexEntry(name string, entry map[string]any) ([]byte, error) {
	return toml.Marshal(map[string]any{"mcp_servers": map[string]any{name: entry}})
}

// 合并多条补丁时仅保留条目自身的表，避免重复声明父表。
func codexEntryBlock(name string, entry map[string]any) (string, error) {
	encoded, err := encodeCodexEntry(name, entry)
	if err != nil {
		return "", fmt.Errorf("编码 MCP 配置失败: %w", err)
	}
	var lines []string
	for line := range strings.SplitSeq(string(encoded), "\n") {
		if strings.TrimSpace(line) != "[mcp_servers]" {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), nil
}

// parseTOMLHeader 解析表头（[a.b] 或 [[a.b]]）的键路径，返回去引号后的各段。非表头行返回 false。
// 引号内的转义按原样比较：托管名称只含裸键字符，不受影响。
func parseTOMLHeader(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimPrefix(s, "[")

	var keys []string
	var part strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				part.WriteByte(c)
				i++
				part.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			} else {
				part.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '.':
			keys = append(keys, part.String())
			part.Reset()
		case ']':
			return append(keys, part.String()), true
		case ' ', '\t':
		default:
			part.WriteByte(c)
		}
	}
	return nil, false
}
