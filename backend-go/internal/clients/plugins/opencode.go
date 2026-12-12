package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tidwall/pretty"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func (s *Service) listOpenCode(ctx context.Context, discover bool, query string, offset int) (Listing, error) {
	listing := emptyListing()
	cfg, err := readOpenCode()
	if err != nil {
		return listing, err
	}
	listing.Revision = cfg.revision()
	listing.Installed = append(listing.Installed, cfg.entries...)
	if discover {
		if err := s.searchNPM(ctx, &listing, "opencode-plugin", query, offset); err != nil {
			return listing, err
		}
	}
	return listing, nil
}

func (s *Service) executeOpenCode(ctx context.Context, action Action) (Outcome, error) {
	cfg, err := readOpenCode()
	if err != nil {
		return Outcome{}, err
	}
	if cfg.revision() != action.Revision {
		return Outcome{}, filetxn.ErrConflict
	}

	switch action.Operation {
	case "add":
		return cfg.add(ctx, strings.TrimSpace(action.ID))
	case "install":
		entry, err := s.catalogEntry("opencode", "", action.ID)
		if err != nil {
			return Outcome{}, err
		}
		return cfg.add(ctx, entry.Name+"@"+entry.Version)
	case "update":
		return s.updateOpenCode(ctx, cfg, action.ID)
	case "remove", "toggle":
		for _, entry := range cfg.entries {
			if entry.ID != action.ID {
				continue
			}
			if !entry.Manageable {
				return Outcome{}, fmt.Errorf("此 OpenCode 插件只能在原生配置中管理")
			}
			if action.Operation == "toggle" && entry.Enabled == action.Enabled {
				return Outcome{Message: "插件状态未变化"}, nil
			}
			return cfg.change(ctx, entry, action.Operation == "toggle")
		}
		return Outcome{}, fmt.Errorf("未找到可管理的 OpenCode 插件")
	default:
		return Outcome{}, fmt.Errorf("未知 OpenCode 插件操作")
	}
}

func (s *Service) updateOpenCode(ctx context.Context, cfg *openCodeConfig, id string) (Outcome, error) {
	var target Entry
	for _, entry := range cfg.entries {
		if entry.ID == id {
			target = entry
			break
		}
	}
	if !target.Updateable {
		return Outcome{}, fmt.Errorf("未找到可更新的 OpenCode 插件")
	}
	var latest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	address := "https://registry.npmjs.org/" + url.PathEscape(target.Name) + "/latest"
	if err := s.fetch(ctx, address, &latest); err != nil {
		return Outcome{}, err
	}
	if latest.Name != target.Name || !exactVersion.MatchString(latest.Version) {
		return Outcome{}, fmt.Errorf("npm 返回的插件名称或版本无效")
	}
	if latest.Version == target.Version {
		return Outcome{Message: "已是最新版本 " + latest.Version}, nil
	}
	item := cfg.root.Get(target.ID)
	if item.IsObject() {
		item = item.Get("package")
	} else if item.IsArray() {
		item = item.Get("0")
	}
	spec := strconv.Quote(target.Name + "@" + latest.Version)
	next := slices.Replace(slices.Clone(cfg.raw), item.Index, item.Index+len(item.Raw), []byte(spec)...)
	return cfg.commit(ctx, next, false, false)
}

func (cfg *openCodeConfig) add(ctx context.Context, spec string) (Outcome, error) {
	name, version := splitNPMVersion(spec)
	if !validOpenCodePackage(name, version) || strings.HasSuffix(spec, "@") {
		return Outcome{}, fmt.Errorf("请输入 npm 包名，可附加精确版本或 @latest")
	}
	for _, entry := range cfg.entries {
		if entry.Name == name {
			return Outcome{}, fmt.Errorf("该插件已配置，请在列表中管理")
		}
	}
	// 无代际标记时使用两代均支持的字符串配置。
	field := "plugin"
	if cfg.root.Get("plugins").Exists() || (!cfg.root.Get("plugin").Exists() && cfg.root.Get("providers").Exists()) {
		field = "plugins"
	}
	next := cfg.insert(field, len(cfg.root.Get(field).Array()), strconv.Quote(spec))
	return cfg.commit(ctx, next, false, false)
}

func (cfg *openCodeConfig) change(ctx context.Context, entry Entry, toggle bool) (Outcome, error) {
	field, pos, _ := strings.Cut(entry.ID, ".")
	index, err := strconv.Atoi(pos)
	if err != nil {
		return Outcome{}, err
	}
	if !entry.Enabled {
		saved := cfg.paused[index]
		next := cfg.raw
		if toggle {
			for _, active := range cfg.entries {
				if active.Enabled && active.Name == entry.Name {
					return Outcome{}, fmt.Errorf("同名插件已启用，请先核对配置")
				}
			}
			next = cfg.insert(saved.Field, saved.Index, saved.Source)
		}
		cfg.paused = slices.Delete(cfg.paused, index, index+1)
		return cfg.commit(ctx, next, true, false)
	}
	if toggle {
		target := cfg.root.Get(entry.ID)
		source := string(cfg.raw[target.Index : target.Index+len(target.Raw)])
		cfg.paused = append(cfg.paused, pausedPlugin{Field: field, Index: index, Source: source})
	}
	return cfg.commit(ctx, cfg.remove(field, index), toggle, toggle)
}

func (cfg *openCodeConfig) commit(ctx context.Context, next []byte, savePaused, pausing bool) (Outcome, error) {
	if next != nil && !json.Valid(pretty.Spec(next)) {
		return Outcome{}, fmt.Errorf("修改后 OpenCode 配置无效，未写入")
	}
	changes := []filetxn.Change{{Path: cfg.path, Previous: cfg.raw, Next: next}}
	paused := cfg.pausedRaw
	if savePaused {
		data, err := json.Marshal(cfg.paused)
		if err != nil {
			return Outcome{}, err
		}
		paused = data
	}
	changes = append(changes, filetxn.Change{Path: cfg.pausedPath(), Previous: cfg.pausedRaw, Next: paused})
	// 停用先备存，启用先恢复。部分写入失败时至少有一份原始条目可用。
	if pausing {
		slices.Reverse(changes)
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if err := filetxn.Commit(changes...); err != nil {
		return Outcome{Committed: filetxn.Committed(err)}, err
	}
	return Outcome{Committed: true, Message: "已保存插件配置。重新启动 OpenCode 后生效。"}, nil
}
