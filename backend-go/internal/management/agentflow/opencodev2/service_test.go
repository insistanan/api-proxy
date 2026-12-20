package opencodev2

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// 仅在临时状态目录写入模拟登记，绝不访问运行中的 OpenCode。
func mockRegistration(t *testing.T, reg registration) {
	t.Helper()
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "opencode")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "service.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalAddress(t *testing.T) {
	for _, raw := range []string{"http://example.org:1234", "http://0.0.0.0:1234", "http://127.0.0.1:0", "https://localhost:443",
		"http://localhost:8000/other", "http://user@localhost:8000", "http://localhost:8000?redirect", "http://localhost:8000#fragment"} {
		if _, err := localAddress(raw); !errors.Is(err, errRegistration) {
			t.Errorf("未拒绝 %s", raw)
		}
	}
	for raw, address := range map[string]string{"http://localhost:1234/": "127.0.0.1:1234", "http://[::1]:1234": "[::1]:1234"} {
		if got, err := localAddress(raw); err != nil || got != address {
			t.Errorf("解析本机地址失败 %s，%v", got, err)
		}
	}
}

func TestDiscoveryReusesPoolAndInvalidatesChangedRegistration(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var authorized atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/info" {
			t.Error("服务发现只允许读取服务信息")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if authorized.Load() {
			user, password, ok := r.BasicAuth()
			if !ok || user != "opencode" || password != "mock-value" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		} else if r.Header.Get("Authorization") != "" {
			t.Error("无密码服务意外收到了认证头")
		}
		if err := json.NewEncoder(w).Encode(serverInfo{PID: 123, Version: "2.6.6"}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	var d Discovery
	reg := registration{ID: "first", URL: srv.URL, PID: 123, Version: "2.6.6"}
	mockRegistration(t, reg)
	first, err := d.connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if same, err := d.connect(t.Context()); err != nil || same != first {
		t.Fatalf("未复用连接池，%v", err)
	}
	reg.Password = "mock-value"
	authorized.Store(true)
	mockRegistration(t, reg)
	if err := d.check(first); !errors.Is(err, errChanged) {
		t.Fatalf("登记改变后仍使用旧连接，%v", err)
	}
	if next, err := d.connect(t.Context()); err != nil || next == first {
		t.Fatalf("未重新核验新登记，%v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.connect(t.Context()); err == nil {
		t.Fatal("关闭后仍允许连接")
	}
}

func TestDiscoveryRejectsInvalidServer(t *testing.T) {
	for name, response := range map[string]string{
		"进程不符": `{"pid":124,"version":"2.6.6"}`,
		"版本不符": `{"pid":123,"version":"2.6.7"}`,
		"旧版":   `{"pid":123,"version":"1.0.0"}`,
		"无效内容": "mock-private-content",
		"重定向":  "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/info" {
					t.Error("跟随了重定向")
				}
				if response == "" {
					http.Redirect(w, r, "/other", http.StatusFound)
					return
				}
				if _, err := w.Write([]byte(response)); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			reg := registration{URL: srv.URL, PID: 123, Version: "2.6.6", Password: "mock-value"}
			if name == "旧版" {
				reg.Version = ""
			}
			mockRegistration(t, reg)
			var d Discovery
			_, err := d.connect(t.Context())
			if err == nil || strings.Contains(err.Error(), "mock-") {
				t.Fatal("不可信服务被接受或错误暴露了私有内容")
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
