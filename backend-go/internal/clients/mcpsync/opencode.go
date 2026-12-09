package mcpsync

import (
	"fmt"
	"maps"
)

// OpenCode 配置代际：V2 把服务器放在 mcp.servers 并使用 disabled，
// V1 直接放在 mcp 下并使用 enabled。写入时沿用文件现有结构。
const (
	openCodeMCPField        = "mcp"
	openCodeMCPServersField = "mcp.servers"
)

// openCodeAdapter 写入 OpenCode 配置（opencode.json / .jsonc）的 MCP 条目。
// 解析（JSONC 去注释）由调用方注入，与 internal/clients/opencode.go 的 normalizeJSONC 保持同一套规则，避免在本包重复实现。
type openCodeAdapter struct {
	path   func() (string, error)
	decode func(raw []byte) (map[string]any, error)
}

// NewOpenCodeAdapter 创建 OpenCode 适配器。decode 负责把 JSON/JSONC 字节解析为对象。
func NewOpenCodeAdapter(path func() (string, error), decode func(raw []byte) (map[string]any, error)) Adapter {
	return openCodeAdapter{path: path, decode: decode}
}

func (openCodeAdapter) Key() AgentKey { return AgentOpenCode }

func (openCodeAdapter) Name() string { return "OpenCode" }

func (a openCodeAdapter) Path() (string, error) { return a.path() }

func (a openCodeAdapter) Read(current []byte) ([]DetectedServer, error) {
	if len(current) == 0 {
		return []DetectedServer{}, nil
	}
	root, err := a.decode(current)
	if err != nil {
		return nil, fmt.Errorf("解析 OpenCode 配置失败: %w", err)
	}
	return readEntries(root, openCodeEntriesField(root), AgentOpenCode)
}

func (a openCodeAdapter) Render(current []byte, desired map[string]Server, managed map[string]struct{}) ([]byte, bool, error) {
	root := map[string]any{}
	if len(current) > 0 {
		parsed, err := a.decode(current)
		if err != nil {
			return nil, false, fmt.Errorf("解析 OpenCode 配置失败: %w", err)
		}
		root = parsed
	}
	field := openCodeEntriesField(root)

	var mcp map[string]any
	var entries map[string]any
	var err error
	if field == openCodeMCPServersField {
		mcp, err = objectField(root, "mcp")
		if err != nil {
			return nil, false, fmt.Errorf("解析 OpenCode 配置失败: %w", err)
		}
		if mcp == nil {
			mcp = map[string]any{}
		}
		entries, err = objectField(mcp, "servers")
	} else {
		entries, err = objectField(root, "mcp")
	}
	if err != nil {
		return nil, false, fmt.Errorf("解析 OpenCode 配置失败: %w", err)
	}
	if entries == nil {
		entries = map[string]any{}
	}

	if !applyManagedEntries(entries, desired, managed, AgentOpenCode, func(server Server) map[string]any {
		return openCodeEntry(field, server)
	}) {
		return current, false, nil
	}

	if field == openCodeMCPServersField {
		if len(entries) == 0 {
			delete(mcp, "servers")
		} else {
			mcp["servers"] = entries
		}
		if len(mcp) == 0 {
			delete(root, "mcp")
		} else {
			root["mcp"] = mcp
		}
	} else if len(entries) == 0 {
		delete(root, "mcp")
	} else {
		root["mcp"] = entries
	}
	data, err := marshalJSON(root)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// openCodeEntriesField 识别 MCP 条目所在的代际位置。
// mcp.servers 或 V2 原生字段表示 V2；顶层 mcp 条目或 V1 provider 表示 V1；
// 空配置按 V2 新建。
func openCodeEntriesField(root map[string]any) string {
	if mcp, ok := root["mcp"].(map[string]any); ok {
		if _, exists := mcp["servers"].(map[string]any); exists {
			return openCodeMCPServersField
		}
		for key := range mcp {
			if key != "servers" && key != "timeout" {
				return openCodeMCPField
			}
		}
	}
	if _, hasV1 := root["provider"]; hasV1 {
		if _, hasV2 := root["providers"]; !hasV2 {
			return openCodeMCPField
		}
	}
	return openCodeMCPServersField
}

// replaceOpenCodeEntry 按目标文件代际写入条目：V2 不写 enabled 标记，
// V1 写 enabled: true，避免把另一代字段混入当前条目。
func replaceOpenCodeEntry(decode func([]byte) (map[string]any, error), raw []byte, name string, entry map[string]any) ([]byte, bool, error) {
	root, err := decode(raw)
	if err != nil {
		return nil, false, err
	}
	field := openCodeEntriesField(root)
	if field == openCodeMCPServersField {
		mcp, err := objectField(root, "mcp")
		if err != nil {
			return nil, false, err
		}
		if mcp == nil {
			mcp = map[string]any{}
		}
		servers, err := objectField(mcp, "servers")
		if err != nil {
			return nil, false, err
		}
		servers = maps.Clone(servers)
		if servers == nil {
			servers = map[string]any{}
		}
		if entry == nil {
			delete(servers, name)
		} else {
			servers[name] = normalizeOpenCodeEntry(entry, true)
		}
		if len(servers) == 0 {
			delete(mcp, "servers")
		} else {
			mcp["servers"] = servers
		}
		if len(mcp) == 0 {
			delete(root, "mcp")
		} else {
			root["mcp"] = mcp
		}
	} else {
		entries, err := objectField(root, "mcp")
		if err != nil {
			return nil, false, err
		}
		entries = maps.Clone(entries)
		if entries == nil {
			entries = map[string]any{}
		}
		if entry == nil {
			delete(entries, name)
		} else {
			entries[name] = normalizeOpenCodeEntry(entry, false)
		}
		if len(entries) == 0 {
			delete(root, "mcp")
		} else {
			root["mcp"] = entries
		}
	}
	data, err := marshalJSON(root)
	return data, true, err
}

func normalizeOpenCodeEntry(entry map[string]any, v2 bool) map[string]any {
	normalized := maps.Clone(entry)
	delete(normalized, "enabled")
	delete(normalized, "disabled")
	if !v2 {
		normalized["enabled"] = true
	}
	return normalized
}

// openCodeEntry 生成 OpenCode 的 mcp 条目。本地进程的 command 是字符串数组（命令与参数合并），环境变量字段名为 environment。
func openCodeEntry(field string, server Server) map[string]any {
	var entry map[string]any
	if server.Transport == TransportHTTP {
		entry = map[string]any{"type": "remote", "url": server.URL}
		if len(server.Headers) > 0 {
			entry["headers"] = anyStringMap(server.Headers)
		}
	} else {
		command := append([]string{server.Command}, server.Args...)
		entry = map[string]any{"type": "local", "command": anyStringList(command)}
		if len(server.Env) > 0 {
			entry["environment"] = anyStringMap(server.Env)
		}
	}
	if field == openCodeMCPField {
		entry["enabled"] = true
	}
	return entry
}
