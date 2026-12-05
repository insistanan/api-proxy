package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/protocol/codec"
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
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20+1))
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
	delete(s.catalogAt, "dsh:runtime")
	previous := s.runtimes[profile]
	s.runtimes[profile] = runtime
	s.mu.Unlock()
	if previous != nil {
		previous.client.CloseIdleConnections()
	}
	connected = true
	return status, nil
}

func (s *Service) runtime(profile string) *dshRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime := s.runtimes[profile]
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	expired := time.Since(runtime.lastUsed) > 30*time.Minute
	runtime.mu.Unlock()
	if expired {
		delete(s.runtimes, profile)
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
	runtime := s.runtimes[""]
	if runtime != nil && runtime.id != id {
		s.mu.Unlock()
		return fmt.Errorf("运行实例连接已更换，请刷新后再断开")
	}
	delete(s.runtimes, "")
	delete(s.catalog, "dsh:runtime")
	delete(s.catalogAt, "dsh:runtime")
	s.mu.Unlock()
	if runtime != nil {
		runtime.client.CloseIdleConnections()
	}
	return nil
}

func (s *Service) CloseRuntimes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, runtime := range s.runtimes {
		runtime.client.CloseIdleConnections()
		delete(s.runtimes, key)
	}
}

type dshChangeResult struct {
	Changed       bool                `json:"changed"`
	Application   string              `json:"application"`
	Stage         string              `json:"stage"`
	Target        string              `json:"target"`
	Error         *dshManagementError `json:"error"`
	Warnings      []string            `json:"warnings"`
	PendingBuilds []string            `json:"pendingBuilds"`
	PackageResult *struct {
		ExitCode     *int              `json:"exitCode"`
		Output       string            `json:"output"`
		Truncated    bool              `json:"truncated"`
		TimedOut     bool              `json:"timedOut"`
		Incompatible []dshIncompatible `json:"incompatible"`
	} `json:"packageResult"`
}

type dshIncompatible struct {
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	RuntimeVersion string            `json:"runtimeVersion"`
	Requirements   map[string]string `json:"requirements"`
}

type dshManagementError struct {
	Code         string            `json:"code"`
	Diagnostic   string            `json:"diagnostic"`
	Incompatible []dshIncompatible `json:"incompatible"`
}

func (e *dshManagementError) String() string {
	if e == nil {
		return "未提供诊断"
	}
	description := e.Code + ": " + e.Diagnostic
	for _, item := range e.Incompatible {
		requirements := codec.MustMarshal(item.Requirements)
		description += fmt.Sprintf("\n%s@%s 要求 %s；当前 DSH %s", item.Name, item.Version, requirements, item.RuntimeVersion)
	}
	return description
}

func dshChangeOutcome(result dshChangeResult) (Outcome, error) {
	outcome := Outcome{Committed: result.Changed || result.PackageResult != nil, Application: result.Application, Message: strings.Join(result.Warnings, "\n")}
	if len(result.PendingBuilds) > 0 {
		outcome.Message += "\nDSH 要求确认依赖构建: " + strings.Join(result.PendingBuilds, ", ") + "；本页面没有自动批准构建脚本。"
	}
	if result.PackageResult != nil && (result.PackageResult.TimedOut || result.PackageResult.ExitCode != nil && *result.PackageResult.ExitCode != 0) {
		return outcome, fmt.Errorf("DSH 包操作失败: %s", shortOutput(result.PackageResult.Output))
	}
	if result.PackageResult != nil && len(result.PackageResult.Incompatible) > 0 {
		return outcome, fmt.Errorf("%s", (&dshManagementError{Code: "incompatible-version", Incompatible: result.PackageResult.Incompatible}).String())
	}
	switch result.Application {
	case "applied":
		outcome.Message = "原生管理器已应用操作。\n" + outcome.Message
	case "restart-required":
		outcome.Message = "配置已保存，DSH 明确要求重启连接的运行实例。\n" + outcome.Message
	case "overridden":
		return outcome, fmt.Errorf("DSH 报告配置被其他来源覆盖，请核对原生配置: %s", result.Error.String())
	case "failed", "cancelled":
		return outcome, fmt.Errorf("DSH %s 阶段%s: %s", result.Stage, result.Application, result.Error.String())
	default:
		return outcome, fmt.Errorf("DSH 返回未知应用状态 %q，请刷新核对", result.Application)
	}
	return outcome, nil
}

func (s *Service) executeDSHRuntime(ctx context.Context, runtime *dshRuntime, action Action, entry *Entry, installed bool, enabled bool) (Outcome, error) {
	args := map[string]any{}
	method := ""
	requestID := uuid.NewString()
	switch action.Operation {
	case "toggle":
		method = "setBundleEnabled"
		args = map[string]any{"name": action.ID, "enabled": action.Enabled}
	case "remove":
		method = "removeBundle"
		args = map[string]any{"name": action.ID}
	case "repair":
		return Outcome{}, fmt.Errorf("运行中的 DSH 不支持直接重装 profile；请停止实例后使用依赖修复")
	case "install":
		if entry == nil {
			return Outcome{}, fmt.Errorf("安装缺少发现目录条目")
		}
		target, registry, _ := strings.Cut(entry.Target, "\n")
		options := map[string]any{"saveExact": true, "requestId": requestID}
		if entry.Version != "" {
			options["expected"] = map[string]string{"name": entry.Name, "version": entry.Version}
		}
		if registry != "" {
			options["registry"] = registry
		}
		if installed {
			method = "updateBundle"
			options = map[string]any{"spec": target, "requestId": requestID}
			if registry != "" {
				options["registry"] = registry
			}
			args = map[string]any{"name": entry.Name, "version": entry.Version, "options": options}
		} else {
			method = "installBundle"
			options["enabled"] = enabled
			args = map[string]any{"spec": target, "options": options}
		}
	default:
		return Outcome{}, fmt.Errorf("运行时不支持此操作")
	}
	// 取消安装不能证明更新后的旧版恢复已结束，因此保留原始 HTTP 请求等待完整结算。
	cancellationMessage := ""
	call := func(destination any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if method != "installBundle" && method != "updateBundle" {
			return runtime.rpc(ctx, "pluginManager/"+method, args, destination)
		}
		nativeCtx, finish := context.WithTimeout(context.Background(), 8*time.Minute)
		defer finish()
		done := make(chan struct{})
		monitorDone := make(chan struct{})
		go func() {
			defer close(monitorDone)
			select {
			case <-done:
				return
			case <-ctx.Done():
			}
			cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var result struct {
				Status string `json:"status"`
			}
			cancelErr := runtime.rpc(cancelCtx, "pluginManager/cancelInstall", map[string]string{"requestId": requestID}, &result)
			cancel()
			if cancelErr != nil {
				cancellationMessage = "原生取消请求失败: " + cancelErr.Error()
			} else {
				cancellationMessage = "原生取消状态: " + result.Status
			}
			grace := time.NewTimer(90 * time.Second)
			defer grace.Stop()
			select {
			case <-done:
			case <-grace.C:
				finish()
			}
		}()
		err := runtime.rpc(nativeCtx, "pluginManager/"+method, args, destination)
		close(done)
		<-monitorDone
		if err != nil {
			runtime.mu.Lock()
			runtime.unconfirmed = requestID
			runtime.mu.Unlock()
			return errors.Join(err, fmt.Errorf("%s；原生操作与恢复的最终结果未确认（请求 %s）。后续变更已暂停；请在原生端核对并停止、重新启动 DSH，再重新连接", cancellationMessage, requestID))
		}
		return nil
	}
	if method == "updateBundle" {
		var result struct {
			From    string           `json:"from"`
			To      string           `json:"to"`
			Step    string           `json:"step"`
			Result  dshChangeResult  `json:"result"`
			Restore *dshChangeResult `json:"restore"`
		}
		if err := call(&result); err != nil {
			return Outcome{Committed: true, NativeRequestID: requestID}, err
		}
		outcome, err := dshChangeOutcome(result.Result)
		outcome.NativeRequestID = requestID
		if cancellationMessage != "" {
			outcome.Message += "\n" + cancellationMessage + "；以下状态以原始更新请求的完整返回为准。"
		}
		if result.Restore != nil {
			restored, restoreErr := dshChangeOutcome(*result.Restore)
			outcome.Committed = outcome.Committed || restored.Committed
			if restoreErr != nil {
				return outcome, errors.Join(err, fmt.Errorf("原生恢复旧版本失败: %w", restoreErr))
			}
			outcome.Message += "\n原生管理器已恢复旧版本 " + result.From + "。" + restored.Message
		}
		return outcome, err
	}
	var result dshChangeResult
	if err := call(&result); err != nil {
		return Outcome{Committed: true, NativeRequestID: requestID}, err
	}
	outcome, err := dshChangeOutcome(result)
	if method == "installBundle" {
		outcome.NativeRequestID = requestID
	}
	if cancellationMessage != "" {
		outcome.Message += "\n" + cancellationMessage + "；安装状态以原始请求的完整返回为准。"
	}
	return outcome, err
}

func (s *Service) ListRuntime(ctx context.Context) (Listing, error) {
	listing := emptyListing()
	runtime := s.runtime("")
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
	if s.runtimes[""] == runtime {
		catalog := map[string]Entry{}
		for _, entry := range listing.Available {
			catalog[entry.ID] = entry
		}
		s.catalog["dsh:runtime"] = catalog
		s.catalogAt["dsh:runtime"] = time.Now()
	}
	s.mu.Unlock()
	listing.Notices = append(listing.Notices, "此处展示连接实例的原生目录与实时加载状态；profile 未核实。更新使用原生兼容性预判及失败恢复；不自动批准依赖构建。")
	return listing, nil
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

func (s *Service) RuntimeVersions(ctx context.Context, name, id string) (DSHVersions, error) {
	result := DSHVersions{}
	runtime := s.runtime("")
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

func (s *Service) executeRemoteDSH(ctx context.Context, action Action) (Outcome, error) {
	runtime := s.runtime("")
	if runtime == nil {
		return Outcome{}, fmt.Errorf("运行实例未连接或已过期，请重新连接")
	}
	if action.Revision == "" || action.Revision != runtime.id {
		return Outcome{}, fmt.Errorf("运行实例连接已更换，请刷新后重新操作")
	}
	runtime.mu.Lock()
	unconfirmed := runtime.unconfirmed
	runtime.mu.Unlock()
	if unconfirmed != "" {
		return Outcome{}, fmt.Errorf("上次原生操作 %s 的最终结果未确认，请核对并重新启动 DSH 后重新连接", unconfirmed)
	}
	if action.Profile != "" {
		return Outcome{}, fmt.Errorf("运行实例操作不能指定未经核实的磁盘 profile")
	}
	status, err := runtime.status(ctx)
	if err != nil {
		return Outcome{}, err
	}
	var bundle *RuntimeBundle
	for index := range status.Bundles {
		if status.Bundles[index].Name == action.ID {
			bundle = &status.Bundles[index]
			break
		}
	}
	if bundle == nil {
		return Outcome{}, fmt.Errorf("当前运行实例没有此组合包")
	}
	if runtimeBundleProtected(*bundle) {
		return Outcome{}, fmt.Errorf("此组合包提供原生管理基础能力，仅展示状态")
	}
	if bundle.ReadOnlyReason != "" {
		return Outcome{}, fmt.Errorf("原生管理器将此组合包设为只读: %s", bundle.ReadOnlyReason)
	}
	if action.Operation == "update" {
		if !bundle.Installed || bundle.Update == "" || !bundle.Removable {
			return Outcome{}, fmt.Errorf("原生管理器不允许更新此组合包")
		}
		versions, err := s.RuntimeVersions(ctx, action.ID, runtime.id)
		if err != nil {
			return Outcome{}, err
		}
		allowed := false
		for _, version := range versions.Versions {
			if version.Version == action.Version && version.Bundle && version.Incompatible == nil {
				allowed = true
			}
		}
		if !allowed {
			return Outcome{}, fmt.Errorf("目标版本不在当前原生兼容版本列表中，请重新检查")
		}
		entry := Entry{Name: action.ID, Version: action.Version, Target: action.ID + "@" + action.Version}
		if versions.Registry != nil && *versions.Registry != "" {
			entry.Target += "\n" + *versions.Registry
		}
		action.Operation = "install"
		return s.executeDSHRuntime(ctx, runtime, action, &entry, true, bundle.Enabled)
	}
	if action.Operation == "install" {
		if bundle.Installed {
			return Outcome{}, fmt.Errorf("此组合包已经安装，请使用检查更新")
		}
		entry, err := s.catalogEntry("dsh", "runtime", action.ID)
		if err != nil {
			return Outcome{}, err
		}
		if !entry.Installable {
			return Outcome{}, fmt.Errorf("此组合包不可安装")
		}
		if entry.Revision != runtime.id || bundle.InstallTarget == nil || entry.Target != bundle.InstallTarget.Spec || entry.Version != bundle.InstallTarget.Version {
			return Outcome{}, fmt.Errorf("原生安装目录已改变，请刷新后重新选择")
		}
		return s.executeDSHRuntime(ctx, runtime, action, &entry, false, true)
	}
	if !bundle.Installed {
		return Outcome{}, fmt.Errorf("组合包尚未安装")
	}
	if action.Operation == "remove" && !bundle.Removable {
		return Outcome{}, fmt.Errorf("原生管理器保护此组合包，不能移除")
	}
	return s.executeDSHRuntime(ctx, runtime, action, nil, true, bundle.Enabled)
}
