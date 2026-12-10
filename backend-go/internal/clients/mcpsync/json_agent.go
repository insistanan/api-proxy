package mcpsync

import "fmt"

type jsonAgent struct {
	key  AgentKey
	name string
	file string
	path func() (string, error)
}

// Claude Code 的用户级 MCP 配置在 .claude.json，不在 settings.json。
func NewClaudeCodeAdapter(path func() (string, error)) Adapter {
	return jsonAgent{AgentClaudeCode, "Claude Code", ".claude.json", path}
}

// pi 使用用户级 mcp.json，不触碰项目级覆盖配置。
func NewPiAdapter(path func() (string, error)) Adapter {
	return jsonAgent{AgentPi, "pi", "pi mcp.json", path}
}

func (a jsonAgent) Key() AgentKey         { return a.key }
func (a jsonAgent) Name() string          { return a.name }
func (a jsonAgent) Path() (string, error) { return a.path() }

func (a jsonAgent) Read(current []byte) ([]DetectedServer, error) {
	root, err := decodeJSONObject(current)
	if err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", a.file, err)
	}
	return readEntries(root, "mcpServers", a.key)
}

func (a jsonAgent) Render(current []byte, desired map[string]Server, managed map[string]struct{}) ([]byte, bool, error) {
	root, err := decodeJSONObject(current)
	if err != nil {
		return nil, false, a.renderError(err)
	}
	next, changed, err := editJSONEntries(root, "mcpServers", func(entries map[string]any) bool {
		return applyManagedEntries(entries, desired, managed, a.key, a.build)
	})
	if !changed {
		if err != nil {
			return nil, false, a.renderError(err)
		}
		return current, false, nil
	}
	return next, err == nil || a.key == AgentPi, err
}

func (a jsonAgent) renderError(err error) error {
	if a.key == AgentClaudeCode {
		return fmt.Errorf("解析 %s 失败: %w", a.file, err)
	}
	return err
}

func (a jsonAgent) build(server Server) map[string]any {
	if a.key == AgentPi {
		return piEntry(server)
	}
	return claudeEntry(server)
}

func (a jsonAgent) EntryCodec() EntryCodec {
	return jsonEntryCodec(a.key, "mcpServers", decodeJSONObject, a.build, a.key == AgentPi)
}

// claudeEntry 生成 Claude Code 的 mcpServers 条目。stdio 与 http 的字段名遵循 Claude Code 的 .claude.json 格式。
// 空的 args、env、headers 不写出，保持文件简洁。
func claudeEntry(server Server) map[string]any {
	if server.Transport == TransportHTTP {
		entry := map[string]any{"type": "http", "url": server.URL}
		if len(server.Headers) > 0 {
			entry["headers"] = anyStringMap(server.Headers)
		}
		return entry
	}
	entry := map[string]any{"type": "stdio", "command": server.Command}
	if len(server.Args) > 0 {
		entry["args"] = anyStringList(server.Args)
	}
	if len(server.Env) > 0 {
		entry["env"] = anyStringMap(server.Env)
	}
	return entry
}

func piEntry(server Server) map[string]any {
	entry := claudeEntry(server)
	entry["enabled"] = true
	return entry
}
