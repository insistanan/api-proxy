package clients

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/api/common"
)

func TestClientSettings_RequiredListsAndRevision(t *testing.T) {
	router := common.NewRouter()
	RegisterSettings(router)
	router.Put("/mcp", NewMCPAPI(nil).Save())
	for _, tc := range []struct {
		path, body string
		status     int
		message    string
	}{
		{"/settings/opencode", `{}`, 400, "OpenCode 配置请求无效"},
		{"/settings/opencode", `{"providers":null}`, 400, "OpenCode 配置请求无效"},
		{"/mcp", `{}`, 400, "MCP 配置请求无效"},
		{"/mcp", `{"servers":[]}`, 428, "revision_required"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("PUT", tc.path, strings.NewReader(tc.body)))
		require.Equal(t, tc.status, rec.Code)
		require.Contains(t, rec.Body.String(), tc.message)
	}
}
