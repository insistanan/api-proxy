package search

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
)

func TestSearchConfig_ReturnEffectiveRevisionAndRejectStaleEdits(t *testing.T) {
	cm, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })
	router := common.NewRouter()
	RegisterAdmin(router, cm, nil)
	request := func(method string, input *settingsForm, status int) settingsForm {
		t.Helper()
		var body bytes.Buffer
		if input != nil {
			require.NoError(t, json.NewEncoder(&body).Encode(input))
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(method, "/search/config", &body))
		require.Equal(t, status, res.Code, res.Body.String())
		require.Contains(t, res.Header().Get("Cache-Control"), "no-store")
		var saved settingsForm
		if status == http.StatusOK {
			require.NoError(t, json.Unmarshal(res.Body.Bytes(), &saved))
			require.Equal(t, saved.SearchSettings.Revision(), saved.Revision)
		}
		return saved
	}
	base := request(http.MethodGet, nil, http.StatusOK)
	form := base
	form.Channels = []config.SearchChannel{{ID: "sample", Name: "Sample", Provider: "searxng", Auth: "none", URL: "https://example.com", Enabled: true, Capabilities: []string{"search"}}}
	saved := request(http.MethodPut, &form, http.StatusOK)
	require.Equal(t, []string{}, saved.Channels[0].Tags)
	require.NotEqual(t, base.Revision, saved.Revision)
	request(http.MethodPut, &base, http.StatusConflict)
	invalid := saved
	invalid.MaxResults = 0
	request(http.MethodPut, &invalid, http.StatusBadRequest)
	invalid = saved
	invalid.Revision = ""
	request(http.MethodPut, &invalid, http.StatusBadRequest)
	require.Equal(t, saved, request(http.MethodGet, nil, http.StatusOK))
}
