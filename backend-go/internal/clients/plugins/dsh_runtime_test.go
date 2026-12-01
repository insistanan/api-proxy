package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func runtimeFixture(t *testing.T, reply func(string, json.RawMessage) (any, bool)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect" {
			if r.URL.Query().Get("token") != "test-token" || r.URL.Query().Get("interactions") != "none" {
				http.Error(w, "invalid token", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "peer", Value: "test-peer", Path: "/", HttpOnly: true})
			w.Header().Set("Location", "/")
			w.WriteHeader(http.StatusFound)
			return
		}
		var request struct {
			Type    string `json:"type"`
			RPCID   string `json:"rpcId"`
			Method  string `json:"method"`
			Payload struct {
				Args json.RawMessage `json:"args"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("请求不是有效 JSON: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Type != "client-request" || r.URL.Path != "/api/"+request.Method || request.RPCID == "" {
			t.Errorf("RPC 请求封装错误: %+v", request)
		}
		if request.Method == "pluginManager/listBundles" || request.Method == "pluginInventory/list" {
			if cookie, err := r.Cookie("peer"); err != nil || cookie.Value != "test-peer" {
				t.Errorf("握手 Cookie 未用于后续 RPC: %v", err)
			}
		}
		value, ok := reply(request.Method, request.Payload.Args)
		result := map[string]any{"ok": ok, "value": value}
		if !ok {
			result["error"] = value
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": request.RPCID, "result": result}); err != nil {
			t.Errorf("写入 RPC 响应失败: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRuntimeConnection_BindsActionsAndPreservesDiagnostics(t *testing.T) {
	server := runtimeFixture(t, func(method string, args json.RawMessage) (any, bool) {
		switch method {
		case "pluginManager/listBundles":
			return []any{map[string]any{"name": "demo", "installed": true, "enabled": false, "rows": []any{map[string]any{"entryId": "entry-1", "moduleName": "demo/plugin"}}}}, true
		case "pluginInventory/list":
			return map[string]any{"entries": []any{map[string]any{"entryId": "entry-1", "moduleName": "demo/plugin", "fiberPhase": "failed", "diagnostic": "加载失败详情"}}}, true
		default:
			t.Errorf("不应请求 %s: %s", method, args)
			return nil, false
		}
	})
	service := New(nil)
	t.Cleanup(service.CloseRuntimes)
	first, err := service.ConnectRuntime(context.Background(), "", server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	if !first.Connected || first.ID == "" || len(first.Entries) != 1 || first.Entries[0].Diagnostic != "加载失败详情" {
		t.Fatalf("运行状态丢失: %+v", first)
	}
	second, err := service.ConnectRuntime(context.Background(), "", server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("重新连接必须更换连接身份")
	}
	if _, err := service.Execute(context.Background(), Action{Agent: "dsh", Runtime: true, ID: "demo", Operation: "toggle", Revision: first.ID}); err == nil {
		t.Fatal("旧连接的操作不应作用到新连接")
	}
	if err := service.DisconnectRuntime(first.ID); err == nil {
		t.Fatal("旧页面不能断开新连接")
	}
	if _, err := service.RuntimeVersions(context.Background(), "demo", first.ID); err == nil {
		t.Fatal("旧连接不能查询新实例的版本")
	}
	if err := service.DisconnectRuntime(second.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeRPC_HTTP200RejectionIsFailure(t *testing.T) {
	server := runtimeFixture(t, func(string, json.RawMessage) (any, bool) {
		return map[string]string{"code": "denied", "message": "管理不可用"}, false
	})
	runtime, err := newDSHRuntime(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.client.CloseIdleConnections)
	var result dshChangeResult
	if err := runtime.rpc(context.Background(), "pluginManager/installBundle", map[string]any{}, &result); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("业务拒绝被当作成功: %v", err)
	}
}

func TestRuntimeUpdate_CancelWaitsForOriginalRestoreResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan struct{})
	server := runtimeFixture(t, func(method string, args json.RawMessage) (any, bool) {
		switch method {
		case "pluginManager/updateBundle":
			cancel()
			<-cancelled
			return map[string]any{"from": "1.0.0", "to": "2.0.0", "step": "install", "result": map[string]any{"application": "cancelled", "stage": "install"}, "restore": map[string]any{"application": "applied", "changed": true}}, true
		case "pluginManager/cancelInstall":
			close(cancelled)
			return map[string]string{"status": "cancelled"}, true
		default:
			t.Errorf("不能用 %s 代替更新完整结算", method)
			return nil, false
		}
	})
	runtime, err := newDSHRuntime(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.client.CloseIdleConnections)
	outcome, err := New(nil).executeDSHRuntime(ctx, runtime, Action{Operation: "install"}, &Entry{Name: "demo", Target: "demo@2.0.0", Version: "2.0.0"}, true, false)
	if err == nil || !outcome.Committed || outcome.NativeRequestID == "" || !strings.Contains(outcome.Message, "已恢复旧版本 1.0.0") {
		t.Fatalf("未保留更新失败与恢复结果: %+v %v", outcome, err)
	}
	if runtime.unconfirmed != "" {
		t.Fatal("已收到完整恢复结果不应标记未确认")
	}
}

func TestRuntimeConnection_RejectsNonLocalTargets(t *testing.T) {
	for _, address := range []string{"https://example.com", "http://192.168.1.2:8080", "http://user:secret@localhost", "http://localhost/path", "http://localhost?token=secret"} {
		if runtime, err := newDSHRuntime(address); err == nil {
			runtime.client.CloseIdleConnections()
			t.Errorf("非本机根地址未被拒绝: %s", address)
		}
	}
	message := runtimeNetworkError(&url.Error{Op: "Get", URL: "http://localhost/connect?token=secret", Err: context.DeadlineExceeded}).Error()
	if strings.Contains(message, "secret") || !strings.Contains(message, context.DeadlineExceeded.Error()) {
		t.Fatalf("网络错误应去除凭据并保留原因: %s", message)
	}
}

func TestDSHChangeOutcome_RequiresExplicitApplication(t *testing.T) {
	for _, application := range []string{"", "failed", "cancelled", "overridden", "unknown"} {
		if _, err := dshChangeOutcome(dshChangeResult{Application: application}); err == nil {
			t.Errorf("状态 %q 不应成功", application)
		}
	}
	outcome, err := dshChangeOutcome(dshChangeResult{Application: "restart-required", Changed: true, PendingBuilds: []string{"native-module"}})
	if err != nil || !outcome.Committed || !strings.Contains(outcome.Message, "native-module") || !strings.Contains(outcome.Message, "重启") {
		t.Fatalf("重启与待批准构建信息丢失: %+v %v", outcome, err)
	}
}

func TestRuntimeUpdate_RejectsIncompatibleVersionBeforeMutation(t *testing.T) {
	server := runtimeFixture(t, func(method string, args json.RawMessage) (any, bool) {
		switch method {
		case "pluginManager/listBundles":
			return []any{map[string]any{"name": "demo", "installed": true, "enabled": false, "removable": true, "update": "registry", "rows": []any{}}}, true
		case "pluginInventory/list":
			return map[string]any{"entries": []any{}}, true
		case "pluginManager/listVersions":
			return map[string]any{"status": "listed", "installed": "1.0.0", "versions": []any{map[string]any{"version": "2.0.0", "bundle": true, "incompatible": map[string]any{"name": "demo", "version": "2.0.0", "runtimeVersion": "0.2.0", "requirements": map[string]string{"dsh": ">=1"}}}}}, true
		default:
			t.Errorf("不兼容版本不能提交变更: %s %s", method, args)
			return nil, false
		}
	})
	service := New(nil)
	t.Cleanup(service.CloseRuntimes)
	status, err := service.ConnectRuntime(context.Background(), "", server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := service.Execute(context.Background(), Action{Agent: "dsh", Runtime: true, Revision: status.ID, ID: "demo", Operation: "update", Version: "2.0.0"})
	if err == nil || outcome.Committed {
		t.Fatalf("不兼容版本应在提交前拒绝: %+v %v", outcome, err)
	}
}
