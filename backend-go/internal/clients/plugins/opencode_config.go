package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"
	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
)

// -id 匹配运行时 ID，不能用 npm 包名代替。停用时保留原始配置及所在位置。
type pausedPlugin struct {
	Field  string `json:"field"`
	Index  int    `json:"index"`
	Source string `json:"source"`
}

type openCodeConfig struct {
	path           string
	raw, pausedRaw []byte
	root           gjson.Result
	paused         []pausedPlugin
	entries        []Entry
}

func (cfg *openCodeConfig) revision() string {
	return filetxn.RevisionSet([]byte(cfg.path), cfg.raw, cfg.pausedRaw)
}
func (cfg *openCodeConfig) pausedPath() string { return cfg.path + ".api-proxy-disabled.json" }

func readOpenCode() (*openCodeConfig, error) {
	path, err := agentpaths.OpenCodeConfig()
	if err != nil {
		return nil, err
	}
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, err
	}
	cfg := &openCodeConfig{path: path, raw: raw}
	document := raw
	if document == nil {
		document = []byte("{}")
	}
	clean := pretty.Spec(document)
	if len(clean) != len(document) || !json.Valid(clean) {
		return nil, fmt.Errorf("OpenCode 配置不是有效的 JSON 或 JSONC")
	}
	cfg.root, err = jsonObject(clean)
	if err != nil {
		return nil, err
	}
	cfg.pausedRaw, err = filetxn.Read(cfg.pausedPath())
	if err != nil {
		return nil, err
	}
	if cfg.pausedRaw != nil {
		if err := json.Unmarshal(cfg.pausedRaw, &cfg.paused); err != nil {
			return nil, fmt.Errorf("读取 OpenCode 停用记录失败: %w", err)
		}
		if cfg.paused == nil {
			return nil, fmt.Errorf("OpenCode 停用记录必须为数组")
		}
	}
	for _, field := range []string{"plugin", "plugins"} {
		list := cfg.root.Get(field)
		if list.Exists() && !list.IsArray() {
			return nil, fmt.Errorf("OpenCode %s 必须是数组", field)
		}
		for i, item := range list.Array() {
			entry, err := openCodeEntry(field, item)
			if err != nil {
				return nil, fmt.Errorf("%s 第 %d 项: %w", field, i+1, err)
			}
			entry.ID = field + "." + strconv.Itoa(i)
			entry.Enabled = true
			cfg.entries = append(cfg.entries, entry)
		}
	}
	for i, saved := range cfg.paused {
		clean := pretty.Spec([]byte(saved.Source))
		if (saved.Field != "plugin" && saved.Field != "plugins") || saved.Index < 0 || !json.Valid(clean) {
			return nil, fmt.Errorf("OpenCode 停用记录第 %d 项格式无效", i+1)
		}
		entry, err := openCodeEntry(saved.Field, gjson.ParseBytes(clean))
		if err != nil || !entry.Manageable {
			return nil, fmt.Errorf("OpenCode 停用记录第 %d 项无效", i+1)
		}
		entry.ID = "paused." + strconv.Itoa(i)
		entry.Updateable = false
		cfg.entries = append(cfg.entries, entry)
	}
	return cfg, nil
}

func openCodeEntry(field string, item gjson.Result) (Entry, error) {
	spec := item
	switch {
	case item.Type == gjson.String:
	case field == "plugin" && item.IsArray() && len(item.Array()) == 2 && item.Get("1").IsObject():
		spec = item.Get("0")
	case field == "plugins" && item.IsObject():
		spec = item.Get("package")
	default:
		return Entry{}, fmt.Errorf("插件条目格式无效")
	}
	if spec.Type != gjson.String || strings.TrimSpace(spec.Str) == "" {
		return Entry{}, fmt.Errorf("插件缺少包名")
	}
	entry := Entry{Scope: "user", Installed: true, Marketplace: "npm"}
	name, version := splitNPMVersion(spec.Str)
	if !validOpenCodePackage(name, version) {
		entry.Name = "本地插件或自定义来源"
		if strings.HasPrefix(spec.Str, "-") || strings.HasPrefix(spec.Str, "opencode.") || strings.HasSuffix(spec.Str, "*") {
			entry.Name = "插件加载规则"
		}
		entry.Marketplace = field
		entry.Reason = "只读，请在 OpenCode 配置中管理"
		return entry, nil
	}
	entry.Name, entry.Version = name, version
	entry.Removable, entry.Manageable, entry.Updateable = true, true, true
	return entry, nil
}

func splitNPMVersion(value string) (string, string) {
	if i := strings.LastIndexByte(value, '@'); i > 0 {
		return value[:i], value[i+1:]
	}
	return value, ""
}

func validOpenCodePackage(name, version string) bool {
	return len(name) <= 214 && npmName.MatchString(name) && !strings.HasPrefix(name, "opencode.") &&
		(version == "" || version == "latest" || exactVersion.MatchString(version))
}

// pretty.Spec 保留字节位置，只替换目标范围，避免重写 JSONC 注释及无关配置。
func (cfg *openCodeConfig) insert(field string, index int, source string) []byte {
	raw := cfg.raw
	if raw == nil {
		raw = []byte("{}\n")
	}
	list := cfg.root.Get(field)
	if !list.Exists() {
		value := strconv.Quote(field) + ":[" + source + "]"
		if len(cfg.root.Map()) != 0 {
			value += ","
		}
		return slices.Insert(slices.Clone(raw), cfg.root.Index+1, []byte(value)...)
	}
	items := list.Array()
	if index < len(items) {
		return slices.Insert(slices.Clone(raw), items[index].Index, []byte(source+",")...)
	}
	at := list.Index + 1
	if len(items) > 0 {
		last := items[len(items)-1]
		at = last.Index + len(last.Raw)
		source = "," + source
	}
	return slices.Insert(slices.Clone(raw), at, []byte(source)...)
}

func (cfg *openCodeConfig) remove(field string, index int) []byte {
	list := cfg.root.Get(field)
	items := list.Array()
	item := items[index]
	start, end := item.Index, item.Index+len(item.Raw)
	raw := slices.Clone(cfg.raw)
	if len(items) == 1 {
		// 末尾追加数字，让 Spec 保留 JSONC 尾逗号，注释里的逗号仍被屏蔽。
		tail := slices.Clone(raw[end : list.Index+len(list.Raw)-1])
		if comma := bytes.IndexByte(pretty.Spec(append(tail, '0', ']')), ','); comma >= 0 {
			raw[end+comma] = ' '
		}
	} else if index > 0 {
		previous := items[index-1]
		at := previous.Index + len(previous.Raw)
		raw[at+strings.IndexByte(list.Raw[at-list.Index:start-list.Index], ',')] = ' '
	} else {
		raw[end+strings.IndexByte(list.Raw[end-list.Index:], ',')] = ' '
	}
	return slices.Delete(raw, start, end)
}
