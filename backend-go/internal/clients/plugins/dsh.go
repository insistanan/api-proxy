package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"gopkg.in/yaml.v3"
	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
)

var profileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,80}$`)
var exactVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?$`)

func dshProfile(profile string) (string, error) {
	if !profileName.MatchString(profile) || profile == "." || profile == ".." {
		return "", fmt.Errorf("profile 名称无效")
	}
	root, err := agentpaths.Root("dsh")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, "profiles", profile)
	if err := agentpaths.Within(filepath.Join(root, "profiles"), path); err != nil {
		return "", err
	}
	return path, nil
}

func readDSHManifest(profile string) (string, []byte, gjson.Result, error) {
	dir, err := dshProfile(profile)
	if err != nil {
		return "", nil, gjson.Result{}, err
	}
	path := filepath.Join(dir, "package.json")
	raw, err := filetxn.Read(path)
	if err != nil {
		return "", nil, gjson.Result{}, err
	}
	if raw == nil {
		return "", nil, gjson.Result{}, fmt.Errorf("profile 尚未初始化，请先用 DSH 创建")
	}
	manifest, err := jsonObject(raw)
	if err != nil {
		return "", nil, manifest, err
	}
	if value := manifest.Get("dsh.profile.bundles"); value.Exists() && !value.IsArray() {
		return "", nil, manifest, fmt.Errorf("DSH bundles 必须为字符串数组")
	}
	return path, raw, manifest, nil
}

func dshProfiles() ([]string, error) {
	root, err := agentpaths.Root("dsh")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	profiles := []string{}
	for _, entry := range entries {
		if entry.IsDir() && profileName.MatchString(entry.Name()) {
			profiles = append(profiles, entry.Name())
		}
	}
	sort.Strings(profiles)
	return profiles, nil
}

func dshProtected(name string) bool {
	return name == "@deepseek-ai/dsh-base" || name == "@deepseek-ai/dsh-web-app" || name == "@deepseek-ai/dsh-desktop-app"
}

func (s *Service) listDSH(ctx context.Context, profile string, discover bool) (Listing, error) {
	listing := emptyListing()
	profiles, err := dshProfiles()
	if err != nil {
		return listing, err
	}
	listing.Profiles = profiles
	if profile == "" {
		for _, candidate := range profiles {
			if candidate != "desktop" {
				profile = candidate
				break
			}
		}
		if profile == "" && len(profiles) > 0 {
			profile = profiles[0]
		}
	}
	listing.Profile = profile
	if profile == "" {
		listing.Notices = append(listing.Notices, "未发现 DSH profile，请先用 DSH 创建运行环境")
		return listing, nil
	}
	path, raw, manifest, err := readDSHManifest(profile)
	if err != nil {
		return listing, err
	}
	listing.Revision = filetxn.Revision(raw)
	selected := map[string]bool{}
	for _, bundle := range manifest.Get("dsh.profile.bundles").Array() {
		if bundle.Type != gjson.String {
			return listing, fmt.Errorf("bundle 选择必须为字符串")
		}
		selected[bundle.String()] = true
	}
	dependencies := manifest.Get("dependencies")
	if dependencies.Exists() && !dependencies.IsObject() {
		return listing, fmt.Errorf("profile dependencies 必须为对象")
	}
	dependencies.ForEach(func(name, version gjson.Result) bool {
		entry := Entry{ID: name.String(), Name: name.String(), Version: version.String(), Scope: profile, Installed: true, Enabled: selected[name.String()], Manageable: profile != "desktop" && !dshProtected(name.String()), Removable: profile != "desktop" && !dshProtected(name.String()), Updateable: false, Revision: listing.Revision}
		if !npmName.MatchString(entry.Name) {
			entry.Manageable = false
			entry.Removable = false
			entry.Reason = "profile 包名无效"
			listing.Installed = append(listing.Installed, entry)
			return true
		}
		packagePath := filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(name.String()), "package.json")
		packageRaw, readErr := os.ReadFile(packagePath)
		if readErr != nil {
			entry.Manageable = false
			entry.Removable = false
			entry.Reason = "依赖已登记，但无法读取实际安装包: " + readErr.Error()
		} else if !gjson.ValidBytes(packageRaw) {
			entry.Manageable = false
			entry.Removable = false
			entry.Reason = "安装包 package.json 无效"
		} else {
			pkg := gjson.ParseBytes(packageRaw)
			entry.Version = pkg.Get("version").String()
			entry.Description = pkg.Get("description").String()
			if !pkg.Get("dsh.bundle.patch").Exists() {
				entry.Manageable = false
				entry.Removable = false
				entry.Reason = "此包是依赖，不是可选择的 DSH 组合包"
			} else {
				protected, inspectErr := dshBundleProtection(filepath.Dir(packagePath), pkg)
				if inspectErr != nil {
					entry.Manageable = false
					entry.Removable = false
					entry.Reason = "无法核验组合包贡献: " + inspectErr.Error()
				} else if protected {
					entry.Manageable = false
					entry.Removable = false
					entry.Reason = "此组合包提供原生管理组件，仅展示状态"
				}
				if reason := dshPlatformReason(pkg); reason != "" && !entry.Enabled {
					entry.Manageable = false
					entry.Reason = reason
				}
			}
		}
		if dshProtected(entry.ID) {
			entry.Reason = "原生管理基础组合包，仅展示状态"
		}
		if profile == "desktop" {
			entry.Reason = "desktop 由 DSH Desktop 自带载体管理，普通 CLI 不支持"
		}
		listing.Installed = append(listing.Installed, entry)
		return true
	})
	sort.Slice(listing.Installed, func(i, j int) bool { return listing.Installed[i].Name < listing.Installed[j].Name })
	patchPath := filepath.Join(filepath.Dir(path), "cordis.patch.yml")
	patchRaw, err := filetxn.Read(patchPath)
	if err != nil {
		return listing, err
	}
	indexes, err := dshIndexes(patchRaw)
	if err != nil {
		return listing, err
	}
	for _, address := range indexes {
		listing.Markets = append(listing.Markets, Market{Name: address, Source: address, Removable: profile != "desktop"})
	}
	if discover {
		for _, address := range indexes {
			var index dshIndex
			if err := s.fetch(ctx, address, &index); err != nil {
				return listing, fmt.Errorf("读取 DSH 索引 %s 失败: %w", address, err)
			}
			if index.Format != 1 {
				return listing, fmt.Errorf("不支持的 DSH 索引格式: %d", index.Format)
			}
			for _, plugin := range index.Plugins {
				if !npmName.MatchString(plugin.Name) {
					return listing, fmt.Errorf("DSH 索引包含无效包名")
				}
				if len(plugin.Versions) == 0 {
					return listing, fmt.Errorf("DSH 索引版本列表为空: %s", plugin.Name)
				}
				for _, version := range plugin.Versions {
					entry, err := parseDSHIndexEntry(address, profile, plugin.Name, plugin.Description, version)
					if err != nil {
						return listing, err
					}
					listing.Available = append(listing.Available, entry)
				}
			}
		}
	}
	for index := range listing.Available {
		for _, installed := range listing.Installed {
			if installed.Name == listing.Available[index].Name && !installed.Removable {
				listing.Available[index].Installable = false
				listing.Available[index].Reason = installed.Reason
			}
		}
	}
	listing.Notices = append(listing.Notices, "DSH 不内置市场索引。可在发现页安装指定版本，也可替换已安装版本；保留已有停用选择。已选中表示加载配置，实际加载、版本兼容性及失败恢复由 DSH 判定。")
	return listing, nil
}

// dshIndex 是 DSH 市场索引（format 1）。
type dshIndex struct {
	Format  int             `json:"format"`
	Title   json.RawMessage `json:"title"`
	Plugins []struct {
		Name        string            `json:"name"`
		Description json.RawMessage   `json:"description"`
		Versions    []dshIndexVersion `json:"versions"`
	} `json:"plugins"`
}

type dshIndexVersion struct {
	Version          string                                             `json:"version"`
	PublishTimestamp *int64                                             `json:"publishTimestamp"`
	Source           struct{ Type, Registry, URL, Commit, Path string } `json:"source"`
}

// parseDSHIndexEntry 校验索引中的单个版本并构造可安装条目；ID 由来源、包名、版本和安装目标决定。
func parseDSHIndexEntry(address, profile, name string, rawDescription json.RawMessage, version dshIndexVersion) (Entry, error) {
	if !exactVersion.MatchString(version.Version) {
		return Entry{}, fmt.Errorf("DSH 索引版本必须为精确 SemVer")
	}
	if version.PublishTimestamp == nil || *version.PublishTimestamp < 0 {
		return Entry{}, fmt.Errorf("DSH 索引缺少有效发布时间")
	}
	entry := Entry{Name: name, Version: version.Version, Marketplace: address, Scope: profile, Installable: profile != "desktop"}
	if len(rawDescription) > 0 {
		description := gjson.ParseBytes(rawDescription)
		entry.Description = description.String()
		if description.IsObject() {
			entry.Description = firstValue(description, "zh-CN", "zh", "en")
		}
	}
	switch version.Source.Type {
	case "npm":
		entry.Target = name + "@" + version.Version
		if version.Source.Registry != "" {
			parsed, err := url.Parse(version.Source.Registry)
			if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" {
				return Entry{}, fmt.Errorf("DSH npm registry 必须为 HTTPS")
			}
			entry.Target += "\n" + version.Source.Registry
		}
	case "git":
		target, err := dshGitTarget(version.Source.URL, version.Source.Commit, version.Source.Path)
		if err != nil {
			return Entry{}, err
		}
		entry.Target = target
	default:
		return Entry{}, fmt.Errorf("未知 DSH 插件来源类型")
	}
	entry.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(address+"\x00"+entry.Name+"\x00"+entry.Version+"\x00"+entry.Target)))
	return entry, nil
}

// 与原生管理器共享排他锁；绝不接管现有锁或遗留 pnpm 运行记录。
func withDSHLock(profile string, action func() error) (result error) {
	dir, err := dshProfile(profile)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, ".plugin-manager", "run.json")); err == nil {
		return fmt.Errorf("该 profile 存在包管理运行记录，请先在 DSH 核对任务状态")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(dir, "package.json.lock")
	lock, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("profile 正在被其他操作使用: %w", err)
	}
	defer func() { result = errors.Join(result, os.Remove(path)) }()
	_, writeErr := lock.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	closeErr := lock.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, ".plugin-manager", "run.json")); err == nil {
		return fmt.Errorf("该 profile 仍有包管理运行记录")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return action()
}

func (s *Service) executeDSH(ctx context.Context, action Action) (Outcome, error) {
	if action.Profile == "desktop" {
		return Outcome{}, fmt.Errorf("desktop profile 需要 Desktop 自带命令载体")
	}
	if action.Operation == "repair" {
		_, raw, _, err := readDSHManifest(action.Profile)
		if err != nil {
			return Outcome{}, err
		}
		if err := filetxn.CheckRevision(action.Revision, raw); err != nil {
			return Outcome{}, err
		}
		output, err := run(ctx, "dsh", "plugin", "--profile", action.Profile, "install")
		if err != nil {
			return Outcome{Committed: true}, err
		}
		return Outcome{Message: "原生依赖重装已完成，请核对 profile 后再启动 DSH。" + shortOutput(output), Committed: true}, nil
	}
	if action.Operation == "install" {
		entry, err := s.catalogEntry("dsh", action.Profile, action.ID)
		if err != nil {
			return Outcome{}, err
		}
		if !entry.Installable || entry.Target == "" {
			return Outcome{}, fmt.Errorf("请先在当前 profile 的发现列表选择可安装版本")
		}
		_, raw, _, err := readDSHManifest(action.Profile)
		if err != nil {
			return Outcome{}, err
		}
		if err := filetxn.CheckRevision(action.Revision, raw); err != nil {
			return Outcome{}, err
		}
		before, err := s.listDSH(ctx, action.Profile, false)
		if err != nil {
			return Outcome{}, err
		}
		knownMarket := false
		for _, market := range before.Markets {
			if market.Source == entry.Marketplace {
				knownMarket = true
			}
		}
		if !knownMarket {
			return Outcome{}, fmt.Errorf("插件来源已移除，请刷新发现列表")
		}
		wasDisabled := false
		for _, installed := range before.Installed {
			if installed.Name == entry.Name {
				if !installed.Removable {
					return Outcome{}, fmt.Errorf("此组合包提供原生基础能力，不支持替换")
				}
				wasDisabled = !installed.Enabled
			}
		}
		target, registry, _ := strings.Cut(entry.Target, "\n")
		args := []string{"plugin", "--profile", action.Profile, "add", target, "--save-exact"}
		if registry != "" {
			args = append(args, "--registry="+registry)
		}
		output, err := run(ctx, "dsh", args...)
		if err != nil {
			return Outcome{Committed: true}, err
		}
		if wasDisabled {
			err = withDSHLock(action.Profile, func() error {
				path, current, manifest, err := readDSHManifest(action.Profile)
				if err != nil {
					return err
				}
				bundles := []string{}
				for _, bundle := range manifest.Get("dsh.profile.bundles").Array() {
					if bundle.String() != entry.Name {
						bundles = append(bundles, bundle.String())
					}
				}
				next, err := setJSON(current, "dsh.profile.bundles", bundles)
				if err != nil {
					return err
				}
				return filetxn.Commit(filetxn.Change{Path: path, Previous: current, Next: next})
			})
			if err != nil {
				return Outcome{Committed: true}, fmt.Errorf("版本已安装，但保留停用选择失败: %w", err)
			}
		}
		return Outcome{Message: "安装命令已完成，请刷新核对组合包选择及加载状态。" + shortOutput(output), Committed: true}, err
	}
	listing, err := s.listDSH(ctx, action.Profile, false)
	if err != nil {
		return Outcome{}, err
	}
	var selected *Entry
	for index := range listing.Installed {
		if listing.Installed[index].ID == action.ID {
			selected = &listing.Installed[index]
			break
		}
	}
	if selected == nil {
		return Outcome{}, fmt.Errorf("未找到此 profile 中的插件")
	}
	if action.Revision != listing.Revision {
		return Outcome{}, filetxn.ErrConflict
	}
	if action.Operation == "remove" {
		if !selected.Removable {
			return Outcome{}, fmt.Errorf("此组合包受原生环境保护，不支持移除")
		}
		output, err := run(ctx, "dsh", "plugin", "--profile", action.Profile, "remove", action.ID)
		if err != nil {
			return Outcome{Committed: true}, err
		}
		return Outcome{Message: "移除命令已完成，请刷新核对。" + shortOutput(output), Committed: true}, err
	}
	if action.Operation != "toggle" || !selected.Manageable {
		return Outcome{}, fmt.Errorf("此操作不受支持: %s", selected.Reason)
	}
	var committed bool
	err = withDSHLock(action.Profile, func() error {
		path, raw, manifest, err := readDSHManifest(action.Profile)
		if err != nil {
			return err
		}
		if err := filetxn.CheckRevision(action.Revision, raw); err != nil {
			return err
		}
		bundles := []string{}
		for _, bundle := range manifest.Get("dsh.profile.bundles").Array() {
			if bundle.String() != action.ID {
				bundles = append(bundles, bundle.String())
			}
		}
		if action.Enabled {
			bundles = append(bundles, action.ID)
		}
		next, err := setJSON(raw, "dsh.profile.bundles", bundles)
		if err != nil {
			return err
		}
		err = filetxn.Commit(filetxn.Change{Path: path, Previous: raw, Next: next})
		committed = err == nil || filetxn.Committed(err)
		return err
	})
	return Outcome{Message: "组合包加载选择已保存；HMR 可能立即应用，否则重启 profile 后生效。实际加载状态请在 DSH 核对。", Committed: committed}, err
}

func dshPatch(raw []byte) (*yaml.Node, error) {
	document := &yaml.Node{}
	if raw == nil {
		document.Kind = yaml.DocumentNode
		document.Content = []*yaml.Node{{Kind: yaml.SequenceNode, Tag: "!!seq"}}
	} else if err := yaml.Unmarshal(raw, document); err != nil {
		return nil, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("DSH patch 必须为 YAML 数组")
	}
	return document, nil
}
func yamlField(node *yaml.Node, name string) *yaml.Node {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == name {
			return node.Content[index+1]
		}
	}
	return nil
}
func ensureYAML(node *yaml.Node, name string, kind yaml.Kind) *yaml.Node {
	if field := yamlField(node, name); field != nil {
		return field
	}
	field := &yaml.Node{Kind: kind}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, field)
	return field
}
func dshIndexes(raw []byte) ([]string, error) {
	document, err := dshPatch(raw)
	if err != nil {
		return nil, err
	}
	indexes := []string{}
	for _, row := range document.Content[0].Content {
		if id := yamlField(row, "id"); id == nil || id.Value != "plugin-market" {
			continue
		}
		config := yamlField(row, "config")
		if config == nil {
			continue
		}
		if config.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("DSH 市场 config 必须为映射")
		}
		values := yamlField(config, "indexes")
		if values == nil {
			continue
		}
		if values.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("DSH indexes 必须为数组")
		}
		for _, value := range values.Content {
			if value.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("DSH 索引源必须为字符串")
			}
			indexes = append(indexes, value.Value)
		}
	}
	return indexes, nil
}

func (s *Service) dshMarket(profile, operation, source, revision string) (Outcome, error) {
	if profile == "desktop" {
		return Outcome{}, fmt.Errorf("desktop profile 由 Desktop 管理")
	}
	parsed, err := url.Parse(source)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return Outcome{}, fmt.Errorf("索引源必须为 HTTPS URL")
	}
	var committed bool
	err = withDSHLock(profile, func() error {
		manifestPath, manifestRaw, _, err := readDSHManifest(profile)
		if err != nil {
			return err
		}
		if err := filetxn.CheckRevision(revision, manifestRaw); err != nil {
			return err
		}
		path := filepath.Join(filepath.Dir(manifestPath), "cordis.patch.yml")
		raw, err := filetxn.Read(path)
		if err != nil {
			return err
		}
		document, err := dshPatch(raw)
		if err != nil {
			return err
		}
		var target *yaml.Node
		for _, row := range document.Content[0].Content {
			if id := yamlField(row, "id"); id != nil && id.Value == "plugin-market" {
				if target != nil {
					return fmt.Errorf("plugin-market 条目重复，请先在 DSH 整理")
				}
				target = row
			}
		}
		if target == nil {
			target = &yaml.Node{Kind: yaml.MappingNode}
			ensureYAML(target, "id", yaml.ScalarNode).Value = "plugin-market"
			ensureYAML(target, "name", yaml.ScalarNode).Value = "@deepseek-ai/dsh-plugin-market"
			document.Content[0].Content = append(document.Content[0].Content, target)
		}
		config := ensureYAML(target, "config", yaml.MappingNode)
		if config.Kind != yaml.MappingNode {
			return fmt.Errorf("plugin-market config 必须为映射")
		}
		indexes := ensureYAML(config, "indexes", yaml.SequenceNode)
		if indexes.Kind != yaml.SequenceNode {
			return fmt.Errorf("indexes 必须为数组")
		}
		next := []*yaml.Node{}
		found := false
		for _, value := range indexes.Content {
			if value.Value == source {
				found = true
				if operation == "remove" {
					continue
				}
			}
			next = append(next, value)
		}
		if operation == "add" && !found {
			next = append(next, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: source})
		} else if operation != "add" && operation != "remove" {
			return fmt.Errorf("未知市场操作")
		}
		indexes.Content = next
		encoded, err := yaml.Marshal(document)
		if err != nil {
			return err
		}
		err = filetxn.Commit(filetxn.Change{Path: path, Previous: raw, Next: encoded})
		committed = err == nil || filetxn.Committed(err)
		return err
	})
	return Outcome{Message: "当前 profile 的市场源已保存；未自动安装或启用实验组合包", Committed: committed}, err
}
