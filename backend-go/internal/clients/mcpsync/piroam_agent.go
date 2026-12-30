package mcpsync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"regexp"
)

const roamStatelessProtocolVersion = "2026-07-28"

var (
	roamServerNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	roamVariablePattern   = regexp.MustCompile(`\$\{[^}]*\}`)
	roamCanonicalName     = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

type piRoamAdapter struct {
	path func() (string, error)
}

// NewPiRoamAdapter 管理 Pi Roam 共享 ~/.config/pi/mcp.json。
// 该文件禁止凭据与请求头、禁止 URL 内嵌凭据与 ${NAME} 变量，并拒绝无法表达为统一模型的条目。
func NewPiRoamAdapter(path func() (string, error)) Adapter {
	return piRoamAdapter{path: path}
}

func (piRoamAdapter) Key() AgentKey           { return AgentPiRoam }
func (piRoamAdapter) Name() string            { return "Pi Roam" }
func (a piRoamAdapter) Path() (string, error) { return a.path() }

func decodeRoamJSONObject(raw []byte) (map[string]any, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	return decodeJSONObject(raw)
}

func (a piRoamAdapter) Read(current []byte) ([]DetectedServer, error) {
	root, err := decodeRoamJSONObject(current)
	if err != nil {
		return nil, fmt.Errorf("解析 pi mcp.json 失败: %w", err)
	}
	entries, err := configEntries(root, "mcpServers")
	if err != nil {
		return nil, err
	}
	result := make([]DetectedServer, 0, len(entries))
	seenCanonical := make(map[string]string, len(entries))
	for _, name := range sortedKeys(entries) {
		detected := DetectedServer{Name: name, Agent: AgentPiRoam}
		entry, ok := entries[name].(map[string]any)
		if !ok {
			detected.Error = "MCP 条目必须是对象"
			result = append(result, detected)
			continue
		}
		server, enabled, err := decodeRoamEntry(name, entry)
		detected.Enabled = enabled
		if err != nil {
			detected.Error = err.Error()
			result = append(result, detected)
			continue
		}
		canonical := canonicalRoamServerName(name)
		if other, exists := seenCanonical[canonical]; exists {
			detected.Error = fmt.Sprintf("工具名与 MCP %s 冲突，Pi Roam 会拒绝此条目", other)
			result = append(result, detected)
			continue
		}
		seenCanonical[canonical] = name
		detected.Server = &server
		for key := range entry {
			if !roamEntryField(key) && !roamExtraField(key) {
				detected.Warning = "含客户端附加设置：保存时保留在原应用，不随条目分发到其他应用"
				break
			}
		}
		result = append(result, detected)
	}
	return result, nil
}

func canonicalRoamServerName(name string) string {
	return roamCanonicalName.ReplaceAllString(name, "_")
}

// roamEntryField 是统一模型接管的字段；合并时会被重新生成。
func roamEntryField(key string) bool {
	switch key {
	case "type", "command", "args", "env", "url", "headers", "enabled":
		return true
	default:
		return false
	}
}

// roamExtraField 是 Pi Roam 支持但统一模型不表达的客户端附加设置，保存时保留。
func roamExtraField(key string) bool {
	switch key {
	case "description", "timeout", "protocol", "cwd":
		return true
	default:
		return false
	}
}

func hasRoamVariable(text string) bool {
	return roamVariablePattern.MatchString(text)
}

func decodeRoamEntry(name string, entry map[string]any) (Server, bool, error) {
	if !roamServerNamePattern.MatchString(name) {
		return Server{}, false, fmt.Errorf("MCP 名称无效（仅允许字母、数字、下划线和连字符）")
	}
	for _, refused := range []string{"auth", "oauth", "headers", "runOn", "shared"} {
		if _, exists := entry[refused]; exists {
			return Server{}, false, fmt.Errorf("Pi Roam 共享 mcp.json 不支持 %s 字段", refused)
		}
	}
	enabled := true
	if raw, exists := entry["enabled"]; exists {
		value, ok := raw.(bool)
		if !ok {
			return Server{}, false, fmt.Errorf("enabled 必须是布尔值")
		}
		enabled = value
	}
	if raw, exists := entry["description"]; exists {
		if _, ok := raw.(string); !ok {
			return Server{}, false, fmt.Errorf("description 必须是字符串")
		}
	}
	if raw, exists := entry["timeout"]; exists {
		number, ok := raw.(json.Number)
		if !ok {
			return Server{}, false, fmt.Errorf("timeout 必须是大于 0 的秒数")
		}
		value, err := number.Float64()
		if err != nil || !(value > 0) {
			return Server{}, false, fmt.Errorf("timeout 必须是大于 0 的秒数")
		}
	}
	if raw, exists := entry["protocol"]; exists {
		value, ok := raw.(string)
		if !ok || (value != "auto" && value != roamStatelessProtocolVersion) {
			return Server{}, false, fmt.Errorf("protocol 仅支持 auto 或 %s", roamStatelessProtocolVersion)
		}
	}
	entryType := ""
	if raw, exists := entry["type"]; exists {
		value, ok := raw.(string)
		if !ok {
			return Server{}, false, fmt.Errorf("type 必须是字符串")
		}
		entryType = value
	}
	if entryType == "sse" {
		return Server{}, false, fmt.Errorf("Pi Roam 不支持旧版 SSE 传输")
	}
	urlRaw, hasURL := entry["url"]
	urlValue, urlIsString := urlRaw.(string)
	if hasURL && urlIsString && (entryType == "" || entryType == "http" || entryType == "streamable-http") {
		parsed, err := url.Parse(urlValue)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Server{}, false, fmt.Errorf("url 必须是 http 或 https 地址")
		}
		if urlHasCredentials(parsed) {
			return Server{}, false, fmt.Errorf("地址不能包含用户信息或密码")
		}
		if hasRoamVariable(urlValue) {
			return Server{}, false, fmt.Errorf("地址不能包含 ${...} 变量引用")
		}
		server := Server{Name: name, Transport: TransportHTTP, URL: urlValue, Agents: []AgentKey{}}
		if enabled {
			server.Agents = []AgentKey{AgentPiRoam}
		}
		if err := server.validate(); err != nil {
			return Server{}, enabled, err
		}
		return server, enabled, nil
	}
	command, commandIsString := entry["command"].(string)
	if !commandIsString || (entryType != "" && entryType != "stdio") {
		return Server{}, false, fmt.Errorf("条目需要 command（stdio）或 url（streamable HTTP）")
	}
	var args []string
	if raw, exists := entry["args"]; exists {
		list, ok := raw.([]any)
		if !ok {
			return Server{}, false, fmt.Errorf("args 必须是字符串数组")
		}
		args = make([]string, 0, len(list))
		for _, item := range list {
			text, ok := item.(string)
			if !ok {
				return Server{}, false, fmt.Errorf("args 必须是字符串数组")
			}
			args = append(args, text)
		}
	}
	if hasRoamVariable(command) {
		return Server{}, false, fmt.Errorf("command 不能包含 ${...} 变量引用")
	}
	for _, arg := range args {
		if hasRoamVariable(arg) {
			return Server{}, false, fmt.Errorf("args 不能包含 ${...} 变量引用")
		}
	}
	var cwd string
	if raw, exists := entry["cwd"]; exists {
		value, ok := raw.(string)
		if !ok {
			return Server{}, false, fmt.Errorf("cwd 必须是字符串")
		}
		cwd = value
		if hasRoamVariable(cwd) {
			return Server{}, false, fmt.Errorf("cwd 不能包含 ${...} 变量引用")
		}
	}
	var env map[string]string
	if raw, exists := entry["env"]; exists {
		object, ok := raw.(map[string]any)
		if !ok {
			return Server{}, false, fmt.Errorf("env 必须是字符串映射")
		}
		env = make(map[string]string, len(object))
		for key, item := range object {
			value, ok := item.(string)
			if !ok {
				return Server{}, false, fmt.Errorf("env 必须是字符串映射")
			}
			if value == "${"+key+"}" {
				continue
			}
			if hasRoamVariable(value) {
				return Server{}, false, fmt.Errorf("env 中 %s 使用了无法表示的变量引用", key)
			}
			env[key] = value
		}
	}
	server := Server{Name: name, Transport: TransportStdio, Command: command, Args: args, Env: env, Agents: []AgentKey{}}
	if enabled {
		server.Agents = []AgentKey{AgentPiRoam}
	}
	if err := server.validate(); err != nil {
		return Server{}, enabled, err
	}
	return server, enabled, nil
}

func urlHasCredentials(parsed *url.URL) bool {
	if parsed == nil || parsed.User == nil {
		return false
	}
	if parsed.User.Username() != "" {
		return true
	}
	password, _ := parsed.User.Password()
	return password != ""
}

func buildRoamEntry(server Server) (map[string]any, error) {
	if err := server.validate(); err != nil {
		return nil, err
	}
	if server.Transport == TransportHTTP {
		if len(server.Headers) > 0 {
			return nil, fmt.Errorf("Pi Roam 共享 mcp.json 不支持 headers 字段，请移除请求头或为 Pi Roam 单独配置连接")
		}
		parsed, err := url.Parse(server.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("Pi Roam 的 URL 必须是 http 或 https 地址")
		}
		if urlHasCredentials(parsed) {
			return nil, fmt.Errorf("Pi Roam 的 URL 不能包含用户信息或密码")
		}
		if hasRoamVariable(server.URL) {
			return nil, fmt.Errorf("Pi Roam 的 URL 不能包含 ${...} 变量引用")
		}
		return map[string]any{"url": server.URL, "enabled": true}, nil
	}
	if hasRoamVariable(server.Command) {
		return nil, fmt.Errorf("Pi Roam 的命令不能包含 ${...} 变量引用")
	}
	entry := map[string]any{"command": server.Command, "enabled": true}
	if len(server.Args) > 0 {
		for _, arg := range server.Args {
			if hasRoamVariable(arg) {
				return nil, fmt.Errorf("Pi Roam 的参数不能包含 ${...} 变量引用")
			}
		}
		entry["args"] = anyStringList(server.Args)
	}
	if len(server.Env) > 0 {
		env := make(map[string]any, len(server.Env))
		for key, value := range server.Env {
			if value == "${"+key+"}" {
				continue
			}
			if hasRoamVariable(value) {
				return nil, fmt.Errorf("Pi Roam 无法表示环境变量 %s 的变量引用（仅支持 NAME 使用 ${NAME} 继承）", key)
			}
			env[key] = value
		}
		if len(env) > 0 {
			entry["env"] = env
		}
	}
	return entry, nil
}

// verifyRoamEntry 判断现有条目是否属于 Pi Roam 可读取的配置，避免把会被客户端拒绝的条目当作可合并对象。
func verifyRoamEntry(entry map[string]any) error {
	if entry == nil {
		return nil
	}
	for _, refused := range []string{"auth", "oauth", "runOn", "shared"} {
		if _, exists := entry[refused]; exists {
			return fmt.Errorf("现有条目包含 Pi Roam 共享 mcp.json 不支持的 %s 字段，请先手动处理", refused)
		}
	}
	if err := validateRoamEntry(entry); err != nil {
		return fmt.Errorf("现有条目无法由 Pi Roam 共享 mcp.json 表示: %w", err)
	}
	return nil
}

// validateRoamEntry 复现 Pi Roam 对基础字段与传输分支的检查；它不包含文件级的凭据、变量和名称冲突规则。
func validateRoamEntry(entry map[string]any) error {
	if raw, exists := entry["enabled"]; exists {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("enabled 必须是布尔值")
		}
	}
	if raw, exists := entry["description"]; exists {
		if _, ok := raw.(string); !ok {
			return fmt.Errorf("description 必须是字符串")
		}
	}
	if raw, exists := entry["timeout"]; exists {
		number, ok := raw.(json.Number)
		if !ok {
			return fmt.Errorf("timeout 必须是大于 0 的秒数")
		}
		value, err := number.Float64()
		if err != nil || !(value > 0) {
			return fmt.Errorf("timeout 必须是大于 0 的秒数")
		}
	}
	if raw, exists := entry["protocol"]; exists {
		value, ok := raw.(string)
		if !ok || (value != "auto" && value != roamStatelessProtocolVersion) {
			return fmt.Errorf("protocol 仅支持 auto 或 %s", roamStatelessProtocolVersion)
		}
	}
	entryType := ""
	if raw, exists := entry["type"]; exists {
		value, ok := raw.(string)
		if !ok {
			return fmt.Errorf("type 必须是字符串")
		}
		entryType = value
	}
	if entryType == "sse" {
		return fmt.Errorf("Pi Roam 不支持旧版 SSE 传输")
	}
	if urlValue, ok := entry["url"].(string); ok {
		if entryType == "" || entryType == "http" || entryType == "streamable-http" {
			parsed, err := url.Parse(urlValue)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return fmt.Errorf("url 必须是 http 或 https 地址")
			}
			if err := validateRoamHeaders(entry["headers"]); err != nil {
				return err
			}
			return nil
		}
	}
	if raw, exists := entry["command"]; exists {
		if _, ok := raw.(string); ok && (entryType == "" || entryType == "stdio") {
			if err := validateRoamArgs(entry["args"]); err != nil {
				return err
			}
			if err := validateRoamEnv(entry["env"]); err != nil {
				return err
			}
			if raw, exists := entry["cwd"]; exists {
				if _, ok := raw.(string); !ok {
					return fmt.Errorf("cwd 必须是字符串")
				}
			}
			return nil
		}
	}
	return fmt.Errorf("条目需要 command（stdio）或 url（streamable HTTP）")
}

func validateRoamHeaders(raw any) error {
	if raw == nil {
		return nil
	}
	headers, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("headers 必须是字符串映射")
	}
	for _, value := range headers {
		if _, ok := value.(string); !ok {
			return fmt.Errorf("headers 必须是字符串映射")
		}
	}
	return nil
}

func validateRoamArgs(raw any) error {
	if raw == nil {
		return nil
	}
	args, ok := raw.([]any)
	if !ok {
		return fmt.Errorf("args 必须是字符串数组")
	}
	for _, item := range args {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("args 必须是字符串数组")
		}
	}
	return nil
}

func validateRoamEnv(raw any) error {
	if raw == nil {
		return nil
	}
	env, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("env 必须是字符串映射")
	}
	for _, value := range env {
		if _, ok := value.(string); !ok {
			return fmt.Errorf("env 必须是字符串映射")
		}
	}
	return nil
}

func mergeRoamEntry(current map[string]any, server Server) (map[string]any, error) {
	built, err := buildRoamEntry(server)
	if err != nil {
		return nil, err
	}
	merged := maps.Clone(current)
	if merged == nil {
		merged = map[string]any{}
	}
	for _, refused := range []string{"auth", "oauth", "runOn", "shared"} {
		if _, exists := merged[refused]; exists {
			return nil, fmt.Errorf("现有条目包含 Pi Roam 共享 mcp.json 不支持的 %s 字段，请先手动处理", refused)
		}
	}
	for key := range merged {
		if roamEntryField(key) {
			delete(merged, key)
		}
	}
	maps.Copy(merged, built)
	return merged, nil
}

func (a piRoamAdapter) Render(current []byte, desired map[string]Server, managed map[string]struct{}) ([]byte, bool, error) {
	root, err := decodeRoamJSONObject(current)
	if err != nil {
		return nil, false, fmt.Errorf("解析 pi mcp.json 失败: %w", err)
	}
	entries, err := configEntries(root, "mcpServers")
	if err != nil {
		return nil, false, err
	}
	if entries == nil {
		entries = map[string]any{}
	}
	changed := false
	for _, name := range sortedKeys(managed) {
		server, wanted := desired[name]
		rawEntry, exists := entries[name]
		currentEntry, isObject := rawEntry.(map[string]any)
		if !wanted {
			if exists {
				if !isObject {
					return nil, false, fmt.Errorf("现有条目 %s 不是对象，请先手动处理", name)
				}
				if err := verifyRoamEntry(currentEntry); err != nil {
					return nil, false, err
				}
				delete(entries, name)
				changed = true
			}
			continue
		}
		if exists && !isObject {
			return nil, false, fmt.Errorf("现有条目 %s 不是对象，请先手动处理", name)
		}
		if existing, enabled, err := decodeRoamEntry(name, currentEntry); err == nil && enabled && sameConfig(existing, server) {
			continue
		}
		if exists {
			if err := verifyRoamEntry(currentEntry); err != nil {
				return nil, false, err
			}
		}
		merged, err := mergeRoamEntry(currentEntry, server)
		if err != nil {
			return nil, false, err
		}
		if !reflect.DeepEqual(entries[name], merged) {
			entries[name] = merged
			changed = true
		}
	}
	if !changed {
		return current, false, nil
	}
	// 写入前按 Pi Roam 规则检查名称冲突，避免生成会被客户端拒绝的文件。
	seen := make(map[string]string, len(entries))
	for _, name := range sortedKeys(entries) {
		canonical := canonicalRoamServerName(name)
		if other, exists := seen[canonical]; exists {
			return nil, false, fmt.Errorf("MCP %s 与 %s 的工具名冲突，Pi Roam 会拒绝该文件", name, other)
		}
		seen[canonical] = name
	}
	putEntryObject(root, "mcpServers", entries)
	data, err := marshalJSON(root)
	if err != nil {
		return nil, false, err
	}
	return data, !bytes.Equal(current, data), nil
}

func (a piRoamAdapter) EntryCodec() EntryCodec {
	return EntryCodec{
		Object: func(raw []byte) (map[string]any, string, error) {
			root, err := decodeRoamJSONObject(raw)
			if err != nil {
				return nil, "", err
			}
			if _, err := configEntries(root, "mcpServers"); err != nil {
				return nil, "", err
			}
			return root, "mcpServers", nil
		},
		Encode: func(_ string, entry map[string]any) ([]byte, error) { return marshalJSON(entry) },
		Decode: func(_ string, raw []byte) (map[string]any, error) {
			return decodeJSONObject(raw)
		},
		Replace: func(raw []byte, name string, entry map[string]any) ([]byte, bool, error) {
			root, err := decodeRoamJSONObject(raw)
			if err != nil {
				return nil, false, err
			}
			return replaceJSONEntry(root, "mcpServers", name, entry)
		},
		Build:  func(server Server) (map[string]any, error) { return buildRoamEntry(server) },
		Enable: func(entry map[string]any) { entry["enabled"] = true },
		Parse: func(name string, entry map[string]any) (Server, bool, error) {
			return decodeRoamEntry(name, entry)
		},
		Merge: func(entry map[string]any, server Server) (map[string]any, error) {
			return mergeRoamEntry(entry, server)
		},
	}
}
