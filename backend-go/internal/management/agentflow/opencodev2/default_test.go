package opencodev2

import (
	"net/http"
	"testing"
)

func TestModel_UsesWorkspaceDefaultAndChecksVariant(t *testing.T) {
	workspace := t.TempDir()
	d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/model/default" || r.URL.Query().Get("location[directory]") != workspace {
			t.Errorf("读取了错误的工作区或额外的模型目录：%s %s", r.Method, r.URL)
			w.WriteHeader(404)
			return
		}
		respond(t, w, map[string]any{"location": location{workspace}, "data": map[string]any{
			"id": "chat", "providerID": "example", "enabled": true,
			"variants": []any{map[string]string{"id": "high"}}, "capabilities": map[string]bool{"tools": true},
		}})
	})
	got, err := d.model(t.Context(), workspace, "", "high", false)
	if err != nil || got.name() != "example/chat" || got.level() != "high" {
		t.Fatalf("默认模型解析错误：%+v，%v", got, err)
	}
	if _, err := d.model(t.Context(), workspace, "", "max", false); err == nil {
		t.Fatal("未拒绝默认模型不支持的等级")
	}
}
