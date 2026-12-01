package clients

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/mcpsync"
)

func TestListClientMCPOnlyReportsNativeEntries(t *testing.T) {
	dir := t.TempDir()
	nativePath := filepath.Join(dir, ".claude.json")
	native := []byte(`{"mcpServers":{"native-demo":{"command":"secret-launcher","env":{"TOKEN":"secret-value"}}}}`)
	require.NoError(t, os.WriteFile(nativePath, native, 0600))
	legacyPath := filepath.Join(dir, "mcp.json")
	legacy := []byte(`{"version":1,"servers":[{"name":"legacy-demo","transport":"stdio","command":"legacy-command"}]}`)
	require.NoError(t, os.WriteFile(legacyPath, legacy, 0600))

	router := gin.New()
	router.GET("/mcp", listClientMCP([]mcpsync.Adapter{
		mcpsync.NewClaudeCodeAdapter(func() (string, error) { return nativePath, nil }),
	}))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/mcp", nil))

	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), "native-demo")
	for _, value := range []string{"legacy-demo", "secret-launcher", "secret-value"} {
		require.NotContains(t, response.Body.String(), value)
	}
	actual, err := os.ReadFile(nativePath)
	require.NoError(t, err)
	require.Equal(t, native, actual)
	actual, err = os.ReadFile(legacyPath)
	require.NoError(t, err)
	require.Equal(t, legacy, actual)
}

func TestMCPManagement_ToggleRestoresNativeExtrasAndRejectsStaleRevision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claude.json")
	original := []byte(`{"theme":"keep","mcpServers":{"demo":{"command":"npx","args":["demo"],"timeout":30000}}}`)
	require.NoError(t, os.WriteFile(path, original, 0600))
	api := &MCPAPI{service: mcpsync.NewService(mcpsync.NewStore(filepath.Join(dir, "mcp.json")),
		mcpsync.NewClaudeCodeAdapter(func() (string, error) { return path, nil }))}
	router := gin.New()
	router.GET("/mcp", api.List())
	router.PUT("/mcp", api.Save())
	router.POST("/mcp/toggle", api.Toggle())
	read := func() mcpStateResponse {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/mcp", nil))
		require.Equal(t, http.StatusOK, response.Code)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		var state mcpStateResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &state))
		return state
	}
	toggle := func(request mcpsync.ToggleRequest) *httptest.ResponseRecorder {
		raw, err := json.Marshal(request)
		require.NoError(t, err)
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/mcp/toggle", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(response, req)
		return response
	}
	state := read()
	require.Len(t, state.Detected, 1)
	require.NotNil(t, state.Detected[0].Server)
	request := mcpsync.ToggleRequest{Revision: state.Revision, AgentRevision: state.Agents[0].Revision,
		Agent: mcpsync.AgentClaudeCode, Server: *state.Detected[0].Server, Enabled: false}
	require.Equal(t, http.StatusOK, toggle(request).Code)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), `"demo"`)
	require.Contains(t, string(raw), `"theme"`)
	// 旧请求不得重放，停用快照可恢复原生附加字段。
	require.Equal(t, http.StatusConflict, toggle(request).Code)
	state = read()
	request.Revision, request.AgentRevision, request.Enabled = state.Revision, state.Agents[0].Revision, true
	require.Equal(t, http.StatusOK, toggle(request).Code)
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"timeout": 30000`)
	require.Contains(t, string(raw), `"theme": "keep"`)
}

func TestMCPManagement_SaveRequiresRevisionAndWritesOnlySelectedClient(t *testing.T) {
	dir := t.TempDir()
	claudePath, codexPath := filepath.Join(dir, "claude.json"), filepath.Join(dir, "config.toml")
	original := []byte(`{"mcpServers":{"native":{"command":"keep"}}}`)
	require.NoError(t, os.WriteFile(claudePath, original, 0600))
	api := &MCPAPI{service: mcpsync.NewService(mcpsync.NewStore(filepath.Join(dir, "mcp.json")),
		mcpsync.NewClaudeCodeAdapter(func() (string, error) { return claudePath, nil }),
		mcpsync.NewCodexAdapter(func() (string, error) { return codexPath, nil }))}
	router := gin.New()
	router.PUT("/mcp", api.Save())
	for _, test := range []struct {
		body string
		code int
	}{
		{`{"servers":[{"name":"demo","transport":"stdio","command":"npx","agents":["codex"]}]}`, http.StatusPreconditionRequired},
		{`{"revision":"","servers":[{"name":"demo","transport":"stdio","command":"npx","agents":["codex"]}]}`, http.StatusOK},
	} {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/mcp", bytes.NewBufferString(test.body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(response, req)
		require.Equal(t, test.code, response.Code, response.Body.String())
	}
	raw, err := os.ReadFile(claudePath)
	require.NoError(t, err)
	require.Equal(t, original, raw)
	raw, err = os.ReadFile(codexPath)
	require.NoError(t, err)
	require.Contains(t, string(raw), "mcp_servers.demo")
}
