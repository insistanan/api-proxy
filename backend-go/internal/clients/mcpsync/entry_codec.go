package mcpsync

import (
	"fmt"
	"maps"
)

// EntryCodec 是开关、接管与所有权检查消费的条目能力。客户端格式由适配器提供。
type EntryCodec struct {
	Object  func([]byte) (map[string]any, string, error)
	Encode  func(string, map[string]any) ([]byte, error)
	Decode  func(string, []byte) (map[string]any, error)
	Replace func([]byte, string, map[string]any) ([]byte, bool, error)
	Build   func(Server) (map[string]any, error)
	Enable  func(map[string]any)
	Parse   func(string, map[string]any) (Server, bool, error)
	Merge   func(map[string]any, Server) (map[string]any, error)
}

type EntryAdapter interface {
	EntryCodec() EntryCodec
}

func codecFor(adapter Adapter) (EntryCodec, error) {
	provider, ok := adapter.(EntryAdapter)
	if !ok {
		return EntryCodec{}, fmt.Errorf("%s 未提供 MCP 条目编辑能力", adapter.Name())
	}
	codec := provider.EntryCodec()
	if codec.Object == nil || codec.Encode == nil || codec.Decode == nil || codec.Replace == nil || codec.Build == nil || codec.Enable == nil || codec.Parse == nil || codec.Merge == nil {
		return EntryCodec{}, fmt.Errorf("%s 的 MCP 条目编辑能力不完整", adapter.Name())
	}
	return codec, nil
}

func (codec EntryCodec) entries(raw []byte) (map[string]any, error) {
	root, field, err := codec.Object(raw)
	if err != nil {
		return nil, err
	}
	return configEntries(root, field)
}

func decodeEntrySnapshot(adapter Adapter, saved DisabledEntry) (map[string]any, error) {
	codec, err := codecFor(adapter)
	if err != nil {
		return nil, err
	}
	return codec.Decode(saved.Name, saved.Config)
}

func jsonEntryCodec(agent AgentKey, field string, decode func([]byte) (map[string]any, error), build func(Server) map[string]any, enabled bool) EntryCodec {
	codec := EntryCodec{
		Object: func(raw []byte) (map[string]any, string, error) {
			root, err := decode(raw)
			return root, field, err
		},
		Encode: func(_ string, entry map[string]any) ([]byte, error) { return marshalJSON(entry) },
		Decode: func(_ string, raw []byte) (map[string]any, error) { return decodeJSONObject(raw) },
		Build:  func(server Server) (map[string]any, error) { return build(server), nil },
		Parse: func(name string, entry map[string]any) (Server, bool, error) {
			return decodeEntry(name, entry, agent)
		},
		Merge: func(entry map[string]any, server Server) (map[string]any, error) {
			return mergeEntry(entry, server, agent, build), nil
		},
		Enable: func(entry map[string]any) {
			if enabled {
				entry["enabled"] = true
			}
		},
	}
	codec.Replace = func(raw []byte, name string, entry map[string]any) ([]byte, bool, error) {
		root, field, err := codec.Object(raw)
		if err != nil {
			return nil, false, err
		}
		return replaceJSONEntry(root, field, name, entry)
	}
	return codec
}

func (a openCodeAdapter) EntryCodec() EntryCodec {
	decode := func(raw []byte) (map[string]any, error) {
		if raw == nil {
			return map[string]any{}, nil
		}
		return a.decode(raw)
	}
	codec := jsonEntryCodec(AgentOpenCode, openCodeMCPField, decode, func(server Server) map[string]any {
		return openCodeEntry(openCodeMCPField, server)
	}, false)
	codec.Object = func(raw []byte) (map[string]any, string, error) {
		root, err := decode(raw)
		if err != nil {
			return nil, "", err
		}
		return root, openCodeEntriesField(root), nil
	}
	codec.Replace = func(raw []byte, name string, entry map[string]any) ([]byte, bool, error) {
		root, field, err := codec.Object(raw)
		if err != nil {
			return nil, false, err
		}
		if entry != nil {
			entry = normalizeOpenCodeEntry(entry, field == openCodeMCPServersField)
		}
		return replaceJSONEntry(root, field, name, entry)
	}
	codec.Merge = func(entry map[string]any, server Server) (map[string]any, error) {
		field := openCodeMCPServersField
		if _, v1 := entry["enabled"]; v1 {
			field = openCodeMCPField
		}
		return mergeEntry(entry, server, AgentOpenCode, func(server Server) map[string]any {
			return openCodeEntry(field, server)
		}), nil
	}
	return codec
}

func replaceJSONEntry(root map[string]any, field, name string, entry map[string]any) ([]byte, bool, error) {
	return editJSONEntries(root, field, func(entries map[string]any) bool {
		if entry == nil {
			delete(entries, name)
		} else {
			entries[name] = entry
		}
		return true
	})
}

func (dshAdapter) EntryCodec() EntryCodec {
	codec := jsonEntryCodec(AgentDSH, "entries", func(raw []byte) (map[string]any, error) {
		entries, err := dshEntries(raw)
		return map[string]any{"entries": entries}, err
	}, dshEntry, true)
	codec.Replace = replaceDSHEntry
	return codec
}

func (codexAdapter) EntryCodec() EntryCodec {
	codec := jsonEntryCodec(AgentCodex, "mcp_servers", decodeCodexConfig, codexEntry, true)
	codec.Encode = encodeCodexEntry
	codec.Decode = func(name string, raw []byte) (map[string]any, error) {
		root, err := decodeCodexConfig(raw)
		if err != nil {
			return nil, err
		}
		entries, err := objectField(root, "mcp_servers")
		if err != nil {
			return nil, err
		}
		entry, ok := entries[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Codex MCP 快照缺少条目: %s", name)
		}
		return entry, nil
	}

	codec.Replace = func(raw []byte, name string, entry map[string]any) ([]byte, bool, error) {
		root, err := decodeCodexConfig(raw)
		if err != nil {
			return nil, false, err
		}
		entries, err := objectField(root, "mcp_servers")
		if err != nil {
			return nil, false, err
		}
		entries = maps.Clone(entries)
		if entries == nil {
			entries = map[string]any{}
		}
		var blocks []string
		if entry == nil {
			delete(entries, name)
		} else {
			entries[name] = entry
			block, err := codexEntryBlock(name, entry)
			if err != nil {
				return nil, false, err
			}
			blocks = append(blocks, block)
		}
		return patchCodexEntries(raw, root, entries, map[string]struct{}{name: {}}, blocks)
	}
	return codec
}
