package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
)

type Service struct {
	cfg       *config.ConfigManager
	mu        sync.Mutex
	busy      map[string]bool
	catalog   map[string]map[string]Entry
	catalogAt map[string]time.Time
	runtimes  map[string]*dshRuntime
}

func New(cfg *config.ConfigManager) *Service {
	return &Service{cfg: cfg, busy: map[string]bool{}, catalog: map[string]map[string]Entry{}, catalogAt: map[string]time.Time{}, runtimes: map[string]*dshRuntime{}}
}
func emptyListing() Listing {
	return Listing{Installed: []Entry{}, Available: []Entry{}, Markets: []Market{}, Profiles: []string{}, Notices: []string{}}
}

func (s *Service) acquire(agent string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[agent] {
		return nil, fmt.Errorf("该客户端已有插件操作，请等待完成")
	}
	s.busy[agent] = true
	return func() { s.mu.Lock(); delete(s.busy, agent); s.mu.Unlock() }, nil
}

func (s *Service) List(ctx context.Context, agent, profile string, discover bool, query string, offset int) (Listing, error) {
	var listing Listing
	var err error
	switch agent {
	case "claude", "codex":
		listing, err = s.listNative(ctx, agent, discover)
	case "opencode":
		listing, err = s.listOpenCode(ctx, discover, query, offset)
	case "pi":
		listing, err = s.listPi(ctx, discover, query, offset)
	case "dsh":
		listing, err = s.listDSH(ctx, profile, discover)
	default:
		return emptyListing(), fmt.Errorf("此客户端不提供插件管理")
	}
	if err != nil {
		return emptyListing(), err
	}
	if discover {
		s.mu.Lock()
		entries := map[string]Entry{}
		for key, at := range s.catalogAt {
			if time.Since(at) > 15*time.Minute {
				delete(s.catalog, key)
				delete(s.catalogAt, key)
			}
		}
		if len(s.catalog) >= 32 {
			var oldest string
			var oldestAt time.Time
			for key, at := range s.catalogAt {
				if oldest == "" || at.Before(oldestAt) {
					oldest = key
					oldestAt = at
				}
			}
			delete(s.catalog, oldest)
			delete(s.catalogAt, oldest)
		}
		for _, entry := range listing.Available {
			entries[entry.ID] = entry
		}
		s.catalog[agent+":"+listing.Profile] = entries
		s.catalogAt[agent+":"+listing.Profile] = time.Now()
		s.mu.Unlock()
	}
	return listing, nil
}

func (s *Service) catalogEntry(agent, profile, id string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := agent + ":" + profile
	entry, exists := s.catalog[key][id]
	if !exists || time.Since(s.catalogAt[key]) > 15*time.Minute {
		return Entry{}, fmt.Errorf("发现目录已过期，请先刷新后再选择版本")
	}
	return entry, nil
}

func (s *Service) Execute(ctx context.Context, action Action) (Outcome, error) {
	release, err := s.acquire(action.Agent)
	if err != nil {
		return Outcome{}, err
	}
	defer release()
	if action.Runtime {
		if action.Agent != "dsh" {
			return Outcome{}, fmt.Errorf("仅 DSH 支持运行实例")
		}
		return s.executeRemoteDSH(ctx, action)
	}
	if action.Agent == "dsh" {
		return s.executeDSH(ctx, action)
	}
	if action.Agent == "opencode" {
		return s.executeOpenCode(ctx, action)
	}
	if action.Agent == "pi" {
		return s.executePi(ctx, action)
	}
	if action.Agent != "claude" && action.Agent != "codex" {
		return Outcome{}, fmt.Errorf("不支持的客户端")
	}
	if !nativeID.MatchString(action.ID) || strings.HasPrefix(action.ID, "-") {
		return Outcome{}, fmt.Errorf("插件标识无效")
	}
	if action.Operation == "install" {
		listing, err := s.listNative(ctx, action.Agent, true)
		if err != nil {
			return Outcome{}, err
		}
		found := false
		for _, entry := range listing.Available {
			if entry.ID == action.ID && entry.Installable {
				found = true
			}
		}
		if !found {
			return Outcome{}, fmt.Errorf("插件不在当前可安装目录中，请刷新发现列表")
		}
	} else {
		listing, err := s.listNative(ctx, action.Agent, false)
		if err != nil {
			return Outcome{}, err
		}
		if action.Agent == "codex" && action.Revision != listing.Revision {
			return Outcome{}, filetxn.ErrConflict
		}
		if err := checkNativeInstalledAction(listing.Installed, action.ID, action.Operation); err != nil {
			return Outcome{}, err
		}
	}
	if action.Agent == "codex" && action.Operation == "toggle" {
		return toggleCodex(action)
	}
	args := []string{"plugin"}
	if action.Agent == "claude" {
		verb := ""
		switch action.Operation {
		case "install":
			verb = "install"
		case "remove":
			verb = "uninstall"
		case "update":
			verb = "update"
		case "toggle":
			if action.Enabled {
				verb = "enable"
			} else {
				verb = "disable"
			}
		default:
			return Outcome{}, fmt.Errorf("未知操作")
		}
		args = append(args, verb, action.ID, "--scope", "user")
		if action.Operation == "remove" {
			args = append(args, "--keep-data")
		}
	} else {
		verb := "add"
		if action.Operation == "remove" {
			verb = "remove"
		} else if action.Operation != "install" && action.Operation != "update" {
			return Outcome{}, fmt.Errorf("未知操作")
		}
		args = append(args, verb, action.ID)
	}
	var disabled bool
	if action.Agent == "codex" && action.Operation == "update" {
		_, raw, err := configuration("codex", "config.toml")
		if err != nil {
			return Outcome{}, err
		}
		var current map[string]any
		if err := toml.Unmarshal(raw, &current); err != nil {
			return Outcome{}, err
		}
		_, market, _ := strings.Cut(action.ID, "@")
		if markets, ok := current["marketplaces"].(map[string]any); ok {
			if source, ok := markets[market].(map[string]any); ok && source["source_type"] == "git" {
				if _, err := actionJSON(ctx, "codex", "plugin", "marketplace", "upgrade", market, "--json"); err != nil {
					return Outcome{Committed: true}, err
				}
			}
		}
		listing, err := s.listNative(ctx, action.Agent, false)
		if err != nil {
			return Outcome{}, err
		}
		for _, entry := range listing.Installed {
			if entry.ID == action.ID {
				disabled = !entry.Enabled
			}
		}
	}
	output, err := actionJSON(ctx, action.Agent, append(args, "--json")...)
	if err != nil {
		return Outcome{Committed: true}, err
	}
	if disabled {
		action.Enabled = false
		action.Revision = ""
		if _, err := toggleCodex(action); err != nil {
			return Outcome{Committed: true}, fmt.Errorf("插件已更新，但恢复停用状态失败: %w", err)
		}
	}
	return Outcome{Message: nativeActionMessage(action.Operation, output), Committed: true}, nil
}

func nativeActionMessage(operation, output string) string {
	if operation == "update" {
		result := gjson.Parse(output)
		version := result.Get("newVersion")
		if version.Type != gjson.String {
			version = result.Get("version")
		}
		versionText := ""
		if version.Type == gjson.String {
			versionText = strings.TrimSpace(version.String())
		}
		if result.Get("updateOutcome").String() == "up_to_date" {
			if versionText == "" {
				return "已是最新版本。"
			}
			return "已是最新版本（" + versionText + "）。"
		}
		if versionText != "" {
			return "已更新至 " + versionText + "，在新会话中生效。"
		}
	}
	return "操作完成，在新会话中生效。"
}

func checkNativeInstalledAction(entries []Entry, id, operation string) error {
	for _, entry := range entries {
		if entry.ID != id || !entry.Manageable {
			continue
		}
		switch operation {
		case "remove":
			if !entry.Removable {
				return fmt.Errorf("此插件不能移除：%s", entry.Reason)
			}
		case "update":
			if !entry.Updateable {
				return fmt.Errorf("此插件不能单独更新：%s", entry.Reason)
			}
		}
		return nil
	}
	return fmt.Errorf("未找到可管理的用户级插件")
}

const codexBundledMarket = "openai-bundled"

func applyNativeDistribution(agent string, entry *Entry) {
	if agent != "codex" {
		return
	}
	switch entry.Marketplace {
	case codexBundledMarket:
		entry.Distribution = "bundled"
		entry.Removable, entry.Installable, entry.Updateable = false, false, false
		entry.Reason = "随 Codex 客户端提供，可启用或停用；版本由客户端维护"
	case "openai-primary-runtime":
		entry.Distribution = "runtime"
	}
}

var nativeID = regexp.MustCompile(`^[A-Za-z0-9_.@/\-]{1,240}$`)
var npmName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9_.-]*/)?[a-z0-9][a-z0-9_.-]*$`)

func shortOutput(text string) string {
	if len(text) > 1000 {
		return text[:1000] + "…"
	}
	return strings.TrimSpace(text)
}

func (s *Service) fetch(ctx context.Context, address string, destination any) error {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("市场地址必须为无凭据的 HTTPS URL")
	}
	client, err := httpclient.DownloadClient(s.cfg, 25*time.Second)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("市场返回 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 16<<20+1))
	if err != nil {
		return err
	}
	if len(raw) > 16<<20 {
		return fmt.Errorf("市场目录超过 16 MiB")
	}
	if err := json.Unmarshal(raw, destination); err != nil {
		return fmt.Errorf("市场目录不是有效 JSON: %w", err)
	}
	return nil
}

func (s *Service) listNative(ctx context.Context, agent string, discover bool) (Listing, error) {
	args := []string{"plugin", "list"}
	if discover {
		args = append(args, "--available")
	}
	args = append(args, "--json")
	raw, err := runJSON(ctx, agent, args...)
	if err != nil {
		return emptyListing(), err
	}
	value := gjson.ParseBytes(raw)
	listing := emptyListing()
	var codexConfig map[string]any
	var configRevision string
	if agent == "codex" {
		_, configRaw, err := configuration("codex", "config.toml")
		if err != nil {
			return listing, err
		}
		if err := toml.Unmarshal(configRaw, &codexConfig); err != nil {
			return listing, fmt.Errorf("读取 Codex 配置失败: %w", err)
		}
		configRevision = filetxn.Revision(configRaw)
		listing.Revision = configRevision
	}
	installed := value.Get("installed")
	if value.IsArray() {
		installed = value
	}
	if !installed.IsArray() {
		return listing, fmt.Errorf("CLI 已安装列表格式不受支持")
	}
	for _, item := range installed.Array() {
		id := firstValue(item, "pluginId", "id")
		if id == "" {
			return listing, fmt.Errorf("插件条目缺少 ID")
		}
		scope := item.Get("scope").String()
		if agent == "codex" {
			scope = "user"
		}
		name, market := nativeEntryIdentity(item, id)
		entry := Entry{ID: id, Name: name, Version: item.Get("version").String(), Description: item.Get("description").String(), Marketplace: market, Scope: scope, Installed: true, Enabled: item.Get("enabled").Bool(), Manageable: scope == "user", Removable: scope == "user", Updateable: scope == "user"}
		if agent == "codex" {
			entry.Revision = configRevision
			if entries, ok := codexConfig["plugins"].(map[string]any); ok {
				if plugin, ok := entries[id].(map[string]any); ok {
					if enabled, ok := plugin["enabled"].(bool); ok {
						entry.Enabled = enabled
					}
				}
			}
		}
		if !entry.Manageable {
			entry.Reason = "仅管理用户级插件，其他范围只读"
		}
		applyNativeDistribution(agent, &entry)
		listing.Installed = append(listing.Installed, entry)
	}
	for _, item := range value.Get("available").Array() {
		id := firstValue(item, "pluginId", "id")
		if id == "" {
			return listing, fmt.Errorf("市场条目缺少 ID")
		}
		name, market := nativeEntryIdentity(item, id)
		entry := Entry{ID: id, Name: name, Description: item.Get("description").String(), Version: item.Get("version").String(), Marketplace: market, Installable: true}
		if item.Get("installPolicy").String() == "NOT_AVAILABLE" {
			entry.Installable = false
			entry.Reason = "客户端策略禁止安装"
		}
		if item.Get("source.source").String() == "command" {
			entry.Installable = false
			entry.Reason = "此来源需要在原生终端确认安装命令"
		}
		applyNativeDistribution(agent, &entry)
		listing.Available = append(listing.Available, entry)
	}
	marketRaw, err := runJSON(ctx, agent, "plugin", "marketplace", "list", "--json")
	if err != nil {
		listing.Notices = append(listing.Notices, "读取市场源失败: "+err.Error())
	} else {
		markets := gjson.ParseBytes(marketRaw)
		if !markets.IsArray() {
			markets = markets.Get("marketplaces")
		}
		if !markets.IsArray() {
			listing.Notices = append(listing.Notices, "CLI 市场列表格式不受支持")
		} else {
			for _, market := range markets.Array() {
				name := market.Get("name").String()
				removable := agent == "claude"
				if agent == "codex" {
					configured, ok := codexConfig["marketplaces"].(map[string]any)
					if ok {
						_, removable = configured[name]
					}
				}
				bundled := agent == "codex" && name == codexBundledMarket
				listing.Markets = append(listing.Markets, Market{Name: name, Source: firstValue(market, "source.repo", "source.url", "source", "root"), Removable: removable && !bundled, Bundled: bundled})
			}
		}
	}
	return listing, nil
}

func nativeEntryIdentity(item gjson.Result, id string) (name, market string) {
	name, market, _ = strings.Cut(id, "@")
	if displayName := item.Get("name").String(); displayName != "" {
		name = displayName
	}
	if market == "" {
		market = item.Get("marketplaceName").String()
	}
	return name, market
}

func firstValue(value gjson.Result, paths ...string) string {
	for _, path := range paths {
		if field := value.Get(path); field.Exists() {
			return field.String()
		}
	}
	return ""
}

func (s *Service) Market(ctx context.Context, agent, profile, operation, source, revision string) (Outcome, error) {
	release, err := s.acquire(agent)
	if err != nil {
		return Outcome{}, err
	}
	defer release()
	if agent == "dsh" {
		return s.dshMarket(profile, operation, source, revision)
	}
	if agent != "claude" && agent != "codex" {
		return Outcome{}, fmt.Errorf("此客户端不支持自定义市场")
	}
	if source == "" || len(source) > 512 || strings.HasPrefix(source, "-") || strings.ContainsAny(source, "\r\n\x00") {
		return Outcome{}, fmt.Errorf("市场源无效")
	}
	if operation != "add" && !nativeID.MatchString(source) {
		return Outcome{}, fmt.Errorf("市场名称无效")
	}
	verb := ""
	switch operation {
	case "add":
		verb = "add"
	case "remove":
		verb = "remove"
	case "refresh":
		verb = "update"
	default:
		return Outcome{}, fmt.Errorf("未知市场操作")
	}
	if agent == "codex" && verb == "update" {
		verb = "upgrade"
	}
	if agent == "codex" && source == codexBundledMarket && operation != "add" {
		return Outcome{}, fmt.Errorf("捆绑市场由 Codex 客户端维护")
	}
	if operation == "remove" {
		listing, err := s.listNative(ctx, agent, false)
		if err != nil {
			return Outcome{}, err
		}
		allowed := false
		for _, market := range listing.Markets {
			if market.Name == source && market.Removable {
				allowed = true
			}
		}
		if !allowed {
			return Outcome{}, fmt.Errorf("仅可移除当前用户配置的市场源")
		}
		if agent == "codex" && revision != listing.Revision {
			return Outcome{}, filetxn.ErrConflict
		}
	}
	_, err = actionJSON(ctx, agent, "plugin", "marketplace", verb, source, "--json")
	if err != nil {
		return Outcome{Committed: true}, err
	}
	return Outcome{Message: "市场配置已更新", Committed: true}, nil
}
