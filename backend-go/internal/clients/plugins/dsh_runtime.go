package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"insistanan/api-proxy/internal/infra/utils"
)

type dshRuntime struct {
	id          string
	base        *url.URL
	client      *http.Client
	mu          sync.Mutex
	lastUsed    time.Time
	unconfirmed string
}

type RuntimeEntry struct {
	EntryID    string  `json:"entryId"`
	ModuleName string  `json:"moduleName"`
	Enabled    bool    `json:"enabled"`
	FiberPhase *string `json:"fiberPhase"`
	Diagnostic string  `json:"diagnostic,omitempty"`
}

type RuntimeBundle struct {
	Name           string              `json:"name"`
	Version        string              `json:"version"`
	Enabled        bool                `json:"enabled"`
	Error          *dshManagementError `json:"error,omitempty"`
	ReadOnlyReason string              `json:"readOnlyReason,omitempty"`
	Removable      bool                `json:"removable"`
	Update         string              `json:"update,omitempty"`
	Installed      bool                `json:"installed"`
	InstallTarget  *struct {
		Spec    string `json:"spec"`
		Version string `json:"version"`
	} `json:"installTarget,omitempty"`
	Description string `json:"description,omitempty"`
	Rows        []struct {
		ModuleName string `json:"moduleName"`
		EntryID    string `json:"entryId"`
	} `json:"rows"`
}

type RuntimeStatus struct {
	ID          string          `json:"id,omitempty"`
	Connected   bool            `json:"connected"`
	Address     string          `json:"address,omitempty"`
	Error       string          `json:"error,omitempty"`
	Unconfirmed string          `json:"unconfirmed,omitempty"`
	Entries     []RuntimeEntry  `json:"entries"`
	Bundles     []RuntimeBundle `json:"bundles"`
}

type DSHVersion struct {
	Version      string           `json:"version"`
	PublishedAt  string           `json:"publishedAt,omitempty"`
	Tags         []string         `json:"tags"`
	Prerelease   bool             `json:"prerelease"`
	Deprecated   string           `json:"deprecated,omitempty"`
	Bundle       bool             `json:"bundle"`
	Incompatible *dshIncompatible `json:"incompatible,omitempty"`
}

type DSHVersions struct {
	Status    string       `json:"status"`
	Installed string       `json:"installed"`
	Registry  *string      `json:"registry"`
	Versions  []DSHVersion `json:"versions"`
	Omitted   int          `json:"omitted"`
	Problem   string       `json:"problem,omitempty"`
	Reason    string       `json:"reason,omitempty"`
}

func runtimeBundleProtected(bundle RuntimeBundle) bool {
	if dshProtected(bundle.Name) {
		return true
	}
	for _, row := range bundle.Rows {
		for name := range protectedDSHPlugins {
			if row.ModuleName == name || strings.HasPrefix(row.ModuleName, name+"/") {
				return true
			}
		}
	}
	return false
}

func newDSHRuntime(address string) (*dshRuntime, error) {
	base, err := url.Parse(strings.TrimSpace(address))
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Path != "" && base.Path != "/" {
		return nil, fmt.Errorf("DSH 地址应为本机 HTTP(S) 根地址")
	}
	host := base.Hostname()
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("仅可连接后端机器上的 localhost 或回环 IP")
	}
	base.Path = ""
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	// 安装 RPC 等待原生包操作结束才返回响应头；超时由各请求上下文控制。
	transport := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: time.Minute, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		var failures []error
		for _, candidate := range addresses {
			if !candidate.IP.IsLoopback() {
				return nil, fmt.Errorf("DSH 地址解析到非回环地址")
			}
			connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
			if err == nil {
				return connection, nil
			}
			failures = append(failures, err)
		}
		return nil, fmt.Errorf("连接本机 DSH 失败: %w", errors.Join(failures...))
	}}
	return &dshRuntime{id: uuid.NewString(), base: base, lastUsed: time.Now(), client: &http.Client{Transport: transport, Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func runtimeNetworkError(err error) error {
	var requestError *url.Error
	if errors.As(err, &requestError) {
		return fmt.Errorf("DSH 连接失败: %w", requestError.Err)
	}
	return fmt.Errorf("DSH 连接失败: %w", err)
}

func (r *dshRuntime) rpc(ctx context.Context, method string, args any, destination any) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	r.mu.Lock()
	r.lastUsed = time.Now()
	r.mu.Unlock()
	id := uuid.NewString()
	body, err := json.Marshal(map[string]any{"type": "client-request", "rpcId": id, "method": method, "payload": map[string]any{"args": args}})
	if err != nil {
		return err
	}
	endpoint := *r.base
	endpoint.Path = "/api/" + method
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	client := *r.client
	client.Timeout = 0
	response, err := client.Do(request)
	if err != nil {
		return runtimeNetworkError(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("DSH RPC 返回 HTTP %d，请核对连接凭据与运行实例", response.StatusCode)
	}
	raw, err := utils.ReadAllWithLimit(response.Body, response.ContentLength, 4<<20)
	if err != nil {
		return err
	}
	if len(raw) > 4<<20 {
		return fmt.Errorf("DSH RPC 响应超过 4 MiB")
	}
	var envelope struct {
		Type   string `json:"type"`
		RPCID  string `json:"rpcId"`
		Result struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error json.RawMessage `json:"error"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("DSH RPC 返回无效 JSON: %w", err)
	}
	if envelope.Type != "server-response" || envelope.RPCID != id {
		return fmt.Errorf("DSH RPC 响应与当前请求不匹配")
	}
	if !envelope.Result.OK {
		return fmt.Errorf("DSH RPC 拒绝操作: %s", shortOutput(string(envelope.Result.Error)))
	}
	if err := json.Unmarshal(envelope.Result.Value, destination); err != nil {
		return fmt.Errorf("DSH RPC 数据格式不受支持: %w", err)
	}
	return nil
}

// 连接凭据只用于本次握手；Cookie 仅保存在后端内存，不写入配置与响应。
func (s *Service) ConnectRuntime(ctx context.Context, profile, address, token string) (RuntimeStatus, error) {
	release, err := s.acquire("dsh")
	if err != nil {
		return RuntimeStatus{}, err
	}
	defer release()
	if profile != "" {
		return RuntimeStatus{}, fmt.Errorf("运行实例不能与未经核实的磁盘 profile 绑定")
	}
	if token == "" || len(token) > 4096 {
		return RuntimeStatus{}, fmt.Errorf("DSH 启动连接凭据无效")
	}
	runtime, err := newDSHRuntime(address)
	if err != nil {
		return RuntimeStatus{}, err
	}
	connected := false
	defer func() {
		if !connected {
			runtime.client.CloseIdleConnections()
		}
	}()
	endpoint := *runtime.base
	endpoint.Path = "/connect"
	endpoint.RawQuery = url.Values{"token": {token}, "interactions": {"none"}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return RuntimeStatus{}, err
	}
	response, err := runtime.client.Do(request)
	if err != nil {
		return RuntimeStatus{}, runtimeNetworkError(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusFound && response.StatusCode != http.StatusSeeOther {
		return RuntimeStatus{}, fmt.Errorf("DSH 连接被拒绝（HTTP %d），请核对启动凭据", response.StatusCode)
	}
	if len(runtime.client.Jar.Cookies(runtime.base)) == 0 {
		return RuntimeStatus{}, fmt.Errorf("DSH 未签发连接 Cookie")
	}
	status, err := runtime.status(ctx)
	if err != nil {
		return RuntimeStatus{}, err
	}
	s.mu.Lock()
	delete(s.catalog, "dsh:runtime")
	previous := s.connectedRuntime
	s.connectedRuntime = runtime
	s.mu.Unlock()
	if previous != nil {
		previous.client.CloseIdleConnections()
	}
	connected = true
	return status, nil
}

func (s *Service) runtime() *dshRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime := s.connectedRuntime
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	expired := time.Since(runtime.lastUsed) > 30*time.Minute
	runtime.mu.Unlock()
	if expired {
		s.connectedRuntime = nil
		runtime.client.CloseIdleConnections()
		return nil
	}
	return runtime
}

func (r *dshRuntime) status(ctx context.Context) (RuntimeStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status := RuntimeStatus{ID: r.id, Connected: true, Address: r.base.String(), Entries: []RuntimeEntry{}, Bundles: []RuntimeBundle{}}
	r.mu.Lock()
	status.Unconfirmed = r.unconfirmed
	r.mu.Unlock()
	if err := r.rpc(ctx, "pluginManager/listBundles", map[string]any{}, &status.Bundles); err != nil {
		return RuntimeStatus{}, err
	}
	if status.Bundles == nil {
		return RuntimeStatus{}, fmt.Errorf("DSH 未返回有效组合包数组")
	}
	var inventory struct {
		Entries []RuntimeEntry `json:"entries"`
	}
	if err := r.rpc(ctx, "pluginInventory/list", map[string]any{}, &inventory); err != nil {
		return RuntimeStatus{}, err
	}
	if inventory.Entries == nil {
		return RuntimeStatus{}, fmt.Errorf("DSH 未返回有效 Loader 条目数组")
	}
	status.Entries = inventory.Entries
	return status, nil
}

func (s *Service) DisconnectRuntime(id string) error {
	release, err := s.acquire("dsh")
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	runtime := s.connectedRuntime
	if runtime != nil && runtime.id != id {
		s.mu.Unlock()
		return fmt.Errorf("运行实例连接已更换，请刷新后再断开")
	}
	s.connectedRuntime = nil
	delete(s.catalog, "dsh:runtime")
	s.mu.Unlock()
	if runtime != nil {
		runtime.client.CloseIdleConnections()
	}
	return nil
}

func (s *Service) CloseRuntimes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connectedRuntime != nil {
		s.connectedRuntime.client.CloseIdleConnections()
		s.connectedRuntime = nil
	}
}

func (s *Service) ListRuntime(ctx context.Context) (Listing, error) {
	listing := emptyListing()
	runtime := s.runtime()
	if runtime == nil {
		listing.Runtime = &RuntimeStatus{Entries: []RuntimeEntry{}, Bundles: []RuntimeBundle{}}
		listing.Notices = append(listing.Notices, "先连接后端机器上运行的 DSH；连接凭据只保存在内存。此实例的 profile 未经核实，与磁盘 profile 独立管理。")
		return listing, nil
	}
	status, err := runtime.status(ctx)
	if err != nil {
		listing.Runtime = &RuntimeStatus{ID: runtime.id, Connected: true, Address: runtime.base.String(), Error: err.Error(), Entries: []RuntimeEntry{}, Bundles: []RuntimeBundle{}}
		return listing, nil
	}
	listing.Runtime = &status
	listing.Revision = runtime.id
	for _, bundle := range status.Bundles {
		entry := Entry{ID: bundle.Name, Name: bundle.Name, Revision: runtime.id, Description: bundle.Description, Version: bundle.Version, Scope: "运行实例（profile 未核实）", Installed: bundle.Installed, Enabled: bundle.Enabled, Manageable: bundle.ReadOnlyReason == "", Removable: bundle.Removable && bundle.ReadOnlyReason == "", Updateable: bundle.Installed && bundle.Update != "" && bundle.Removable && bundle.ReadOnlyReason == ""}
		if bundle.ReadOnlyReason != "" {
			entry.Reason = bundle.ReadOnlyReason
		}
		if runtimeBundleProtected(bundle) {
			entry.Manageable = false
			entry.Removable = false
			entry.Updateable = false
			entry.Installable = false
			entry.Reason = "此组合包提供原生管理基础能力，仅展示状态"
		}
		if bundle.Error != nil {
			entry.Reason = bundle.Error.String()
			entry.Compatibility = entry.Reason
		}
		if bundle.Installed {
			listing.Installed = append(listing.Installed, entry)
		} else if bundle.InstallTarget != nil && bundle.InstallTarget.Spec != "" {
			entry.Target = bundle.InstallTarget.Spec
			entry.Version = bundle.InstallTarget.Version
			entry.Installable = bundle.ReadOnlyReason == "" && !runtimeBundleProtected(bundle)
			listing.Available = append(listing.Available, entry)
		}
	}
	s.mu.Lock()
	if s.connectedRuntime == runtime {
		s.cacheCatalogLocked("dsh:runtime", listing.Available)
	}
	s.mu.Unlock()
	listing.Notices = append(listing.Notices, "此处展示连接实例的原生目录与实时加载状态；profile 未核实。更新使用原生兼容性预判及失败恢复；不自动批准依赖构建。")
	return listing, nil
}

func (s *Service) RuntimeVersions(ctx context.Context, name, id string) (DSHVersions, error) {
	result := DSHVersions{}
	runtime := s.runtime()
	if runtime == nil {
		return result, fmt.Errorf("运行实例未连接或已过期")
	}
	if id == "" || runtime.id != id {
		return result, fmt.Errorf("运行实例连接已更换，请刷新后重新检查更新")
	}
	if !npmName.MatchString(name) {
		return result, fmt.Errorf("组合包名称无效")
	}
	if err := runtime.rpc(ctx, "pluginManager/listVersions", map[string]string{"name": name}, &result); err != nil {
		return result, err
	}
	if result.Status != "listed" && result.Status != "refused" {
		return result, fmt.Errorf("原生版本列表状态不受支持")
	}
	if result.Status == "listed" && result.Versions == nil {
		return result, fmt.Errorf("原生版本列表缺少版本数组")
	}
	if result.Versions == nil {
		result.Versions = []DSHVersion{}
	}
	return result, nil
}
