package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/protocol/codec"
)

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
	call := func(destination any) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		cancellationMessage, err := callDSHInvoke(ctx, runtime, method, args, requestID, destination)
		if err != nil && (method == "installBundle" || method == "updateBundle") {
			runtime.mu.Lock()
			runtime.unconfirmed = requestID
			runtime.mu.Unlock()
			return cancellationMessage, errors.Join(err, fmt.Errorf("%s；原生操作与恢复的最终结果未确认（请求 %s）。后续变更已暂停；请在原生端核对并停止、重新启动 DSH，再重新连接", cancellationMessage, requestID))
		}
		return cancellationMessage, err
	}
	if method == "updateBundle" {
		var result struct {
			From    string           `json:"from"`
			To      string           `json:"to"`
			Step    string           `json:"step"`
			Result  dshChangeResult  `json:"result"`
			Restore *dshChangeResult `json:"restore"`
		}
		cancellationMessage, callErr := call(&result)
		if callErr != nil {
			return Outcome{Committed: true, NativeRequestID: requestID}, callErr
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
	cancellationMessage, callErr := call(&result)
	if callErr != nil {
		return Outcome{Committed: true, NativeRequestID: requestID}, callErr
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

func callDSHInvoke(ctx context.Context, runtime *dshRuntime, method string, args map[string]any, requestID string, destination any) (string, error) {
	if method != "installBundle" && method != "updateBundle" {
		return "", runtime.rpc(ctx, "pluginManager/"+method, args, destination)
	}
	nativeCtx, finish := context.WithTimeout(context.Background(), 8*time.Minute)
	defer finish()
	done := make(chan struct{})
	monitorDone := make(chan struct{})
	cancellationMessage := ""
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
	return cancellationMessage, err
}

func (s *Service) executeRemoteDSH(ctx context.Context, action Action) (Outcome, error) {
	runtime := s.runtime()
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
		if !slices.ContainsFunc(versions.Versions, func(version DSHVersion) bool {
			return version.Version == action.Version && version.Bundle && version.Incompatible == nil
		}) {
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
