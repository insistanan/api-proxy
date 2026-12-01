package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/filetxn"
)

var piResources = []string{"extensions", "skills", "prompts", "themes"}

func piPackageSource(value gjson.Result) string {
	if value.Type == gjson.String {
		return value.String()
	}
	return value.Get("source").String()
}
func piDisabled(value gjson.Result) bool {
	for _, name := range piResources {
		resource := value.Get(name)
		if !resource.IsArray() || len(resource.Array()) != 0 {
			return false
		}
	}
	return true
}

func (s *Service) listPi(ctx context.Context, discover bool, query string, offset int) (Listing, error) {
	query = strings.TrimSpace(query)
	if discover && (len(query) > 256 || offset < 0 || offset > 100000) {
		return emptyListing(), fmt.Errorf("npm 搜索最多 256 字节，分页偏移需在 0–100000 范围内")
	}
	_, raw, err := configuration("pi", "settings.json")
	if err != nil {
		return emptyListing(), err
	}
	settings, err := jsonObject(raw)
	if err != nil {
		return emptyListing(), err
	}
	listing := emptyListing()
	listing.Revision = filetxn.Revision(raw)
	packages := settings.Get("packages")
	if packages.Exists() && !packages.IsArray() {
		return listing, fmt.Errorf("pi packages 必须为数组")
	}
	for _, pkg := range packages.Array() {
		source := piPackageSource(pkg)
		if source == "" {
			return listing, fmt.Errorf("pi 包条目缺少 source")
		}
		name, version := piPackageName(source)
		entry := Entry{ID: source, Name: name, Version: version, Scope: "user", Installed: true, Enabled: !piDisabled(pkg), Manageable: true, Removable: true, Updateable: strings.HasPrefix(source, "npm:") || strings.HasPrefix(source, "git:"), Revision: listing.Revision}
		listing.Installed = append(listing.Installed, entry)
	}
	if discover {
		var result struct {
			Objects []struct {
				Package struct{ Name, Version, Description string }
			}
			Total *int
		}
		address := "https://registry.npmjs.org/-/v1/search?text=" + url.QueryEscape(strings.TrimSpace("keywords:pi-package "+query)) + fmt.Sprintf("&size=250&from=%d", offset)
		if err := s.fetch(ctx, address, &result); err != nil {
			return listing, err
		}
		if result.Total == nil || *result.Total < 0 || len(result.Objects) > 250 {
			return listing, fmt.Errorf("npm 搜索响应缺少有效总数或超出分页上限")
		}
		listing.Discovery = &Discovery{Query: query, Offset: offset, Total: *result.Total}
		for _, object := range result.Objects {
			pkg := object.Package
			if !npmName.MatchString(pkg.Name) || !exactVersion.MatchString(pkg.Version) {
				return listing, fmt.Errorf("npm 目录含无效包名或版本")
			}
			listing.Available = append(listing.Available, Entry{ID: "npm:" + pkg.Name + "@" + pkg.Version, Name: pkg.Name, Version: pkg.Version, Description: pkg.Description, Marketplace: "npm", Installable: true, Target: "npm:" + pkg.Name + "@" + pkg.Version})
		}
		listing.Markets = append(listing.Markets, Market{Name: "npm pi-package", Source: "https://registry.npmjs.org"})
	}
	listing.Notices = append(listing.Notices, "资源过滤为已配置状态；CLI 安装是否完整、实际加载是否成功须以原生客户端为准")
	return listing, nil
}

func (s *Service) executePi(ctx context.Context, action Action) (Outcome, error) {
	if action.Operation == "install" {
		entry, err := s.catalogEntry("pi", "", action.ID)
		if err != nil {
			return Outcome{}, err
		}
		if !entry.Installable || entry.Target == "" {
			return Outcome{}, fmt.Errorf("请先刷新发现列表并选择明确版本")
		}
		output, err := run(ctx, "pi", "install", entry.Target)
		if err != nil {
			return Outcome{Committed: true}, err
		}
		return Outcome{Message: "安装完成，新会话中生效。" + shortOutput(output), Committed: true}, err
	}
	path, raw, err := configuration("pi", "settings.json")
	if err != nil {
		return Outcome{}, err
	}
	if err := filetxn.CheckRevision(action.Revision, raw); err != nil {
		return Outcome{}, err
	}
	settings, err := jsonObject(raw)
	if err != nil {
		return Outcome{}, err
	}
	packages := settings.Get("packages").Array()
	position := -1
	for index, pkg := range packages {
		if piPackageSource(pkg) == action.ID {
			position = index
			break
		}
	}
	if position < 0 {
		return Outcome{}, fmt.Errorf("插件不在用户级配置中")
	}
	if strings.HasPrefix(action.ID, "-") {
		return Outcome{}, fmt.Errorf("包来源不能以选项符号开头")
	}
	if action.Operation == "remove" && !strings.HasPrefix(action.ID, "npm:") && !strings.HasPrefix(action.ID, "git:") {
		var entries []any
		if err := json.Unmarshal([]byte(settings.Get("packages").Raw), &entries); err != nil {
			return Outcome{}, err
		}
		entries = append(entries[:position], entries[position+1:]...)
		next, err := setJSON(raw, "packages", entries)
		if err != nil {
			return Outcome{}, err
		}
		err = filetxn.Commit(filetxn.Change{Path: path, Previous: raw, Next: next})
		return Outcome{Message: "本地来源已从用户级配置移除，原目录保留", Committed: err == nil || filetxn.Committed(err)}, err
	}
	if action.Operation == "remove" || action.Operation == "update" {
		verb := "remove"
		if action.Operation == "update" {
			verb = "update"
		}
		output, err := run(ctx, "pi", verb, action.ID)
		if err != nil {
			return Outcome{Committed: true}, err
		}
		return Outcome{Message: "操作完成。" + shortOutput(output), Committed: true}, err
	}
	if action.Operation != "toggle" {
		return Outcome{}, fmt.Errorf("未知操作")
	}
	var entries []any
	if err := json.Unmarshal([]byte(settings.Get("packages").Raw), &entries); err != nil {
		return Outcome{}, err
	}
	pkg := packages[position]
	if action.Enabled == !piDisabled(pkg) {
		return Outcome{Message: "选择未变化"}, nil
	}
	object := map[string]any{}
	if pkg.IsObject() {
		if err := json.Unmarshal([]byte(pkg.Raw), &object); err != nil {
			return Outcome{}, err
		}
	} else {
		object["source"] = pkg.String()
	}
	if action.Enabled {
		if !pkg.Get("apiProxyFilters").Exists() {
			return Outcome{}, fmt.Errorf("此包由原生过滤设置停用，没有本页面保存的原过滤；请先在 pi 确定需加载的资源")
		}
		for _, name := range piResources {
			delete(object, name)
		}
		if saved, exists := object["apiProxyFilters"]; exists {
			filters, ok := saved.(map[string]any)
			if !ok {
				return Outcome{}, fmt.Errorf("保存的资源过滤格式无效")
			}
			for _, name := range piResources {
				if value, exists := filters[name]; exists {
					object[name] = value
				}
			}
			delete(object, "apiProxyFilters")
		}
	} else {
		filters := map[string]any{}
		for _, name := range piResources {
			if value, exists := object[name]; exists {
				filters[name] = value
			}
			object[name] = []any{}
		}
		object["apiProxyFilters"] = filters
	}
	entries[position] = object
	next, err := setJSON(raw, "packages", entries)
	if err != nil {
		return Outcome{}, err
	}
	err = filetxn.Commit(filetxn.Change{Path: path, Previous: raw, Next: next})
	return Outcome{Message: "资源加载选择已保存，新会话中生效", Committed: err == nil || filetxn.Committed(err)}, err
}

func piPackageName(source string) (string, string) {
	value := strings.TrimPrefix(source, "npm:")
	if !strings.HasPrefix(source, "npm:") {
		return source, ""
	}
	if index := strings.LastIndex(value, "@"); index > 0 {
		return value[:index], value[index+1:]
	}
	return value, ""
}
