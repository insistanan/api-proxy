package clients

import (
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
