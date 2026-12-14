package officialskills

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfficialScripts(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("脚本需要 Node.js")
	}
	user := t.TempDir()
	t.Setenv("USERPROFILE", user)
	t.Setenv("HOME", user)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		}
		switch {
		case body["operation"] == "capabilities":
			_, _ = w.Write([]byte(`{"maxResults":10,"channels":[{"id":"sample","capabilities":["search","read"],"filters":["domains","from","to"]}]}`))
		case r.URL.Path == "/v1/search" && body["channelId"] == "sample":
			if body["language"] != nil {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"当前搜索渠道不支持参数 language"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"title":"sample","url":"https://example.org"}]}`))
		case r.URL.Path == "/v1/search/read" && body["channelId"] == "sample":
			_, _ = w.Write([]byte(`{"document":{"content":"sample"}}`))
		case r.URL.Path == "/v1/images/generations" && body["model"] == "demo", r.URL.Path == "/v1/images/edits" && r.FormValue("model") == "demo":
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="}]}`))
		default:
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	researchDir := filepath.Join(user, "Research")
	local := Local{server.URL, "test-only", []string{"demo"}, researchDir}
	for _, pkg := range Catalog {
		edit, err := View(pkg.ID, local)
		require.NoError(t, err)
		require.Empty(t, edit.Key)
		edit.Searches = 1
		if pkg.ID == "generate-image" {
			require.Equal(t, "gpt-image-2", edit.Model)
			edit.Model = "demo"
		}
		if pkg.ID == "web-research" {
			edit.Language = "zh"
			edit.SaveSources = true
			require.Equal(t, researchDir, edit.SaveDir)
		}
		require.NoError(t, Save(pkg.ID, local, edit))
		require.Error(t, Save(pkg.ID, local, edit))
		files, err := pkg.Files()
		require.NoError(t, err)
		for path, data := range files {
			out := filepath.Join(user, pkg.ID, path)
			require.NoError(t, os.MkdirAll(filepath.Dir(out), 0700))
			require.NoError(t, os.WriteFile(out, data, 0600))
		}
	}
	run := func(script string, args ...string) string {
		cmd := exec.Command("node", append([]string{filepath.Join(user, script)}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	web := "web-research/scripts/search.mjs"
	require.Contains(t, run(web, "providers"), "sample")
	require.Contains(t, run(web, "search", "--query", "term", "--run", "topic"), "example.org")
	require.Contains(t, run(web, "read", "--url", "https://example.org", "--run", "topic"), "sample")
	searchDoc, err := os.ReadFile(filepath.Join(researchDir, "topic", "search-1.md"))
	require.NoError(t, err)
	require.Contains(t, string(searchDoc), "# 搜索：term")
	require.Contains(t, string(searchDoc), "https://example.org")
	readDoc, err := os.ReadFile(filepath.Join(researchDir, "topic", "read-1.md"))
	require.NoError(t, err)
	require.Contains(t, string(readDoc), "sample")
	img := "generate-image/scripts/generate.mjs"
	require.Contains(t, run(img, "--prompt", "test", "--project", user), "images")
	images, err := os.ReadDir(filepath.Join(user, "temp", "images"))
	require.NoError(t, err)
	require.Len(t, images, 1)
	require.Contains(t, run(img, "--prompt", "edit", "--project", user, "--image", filepath.Join(user, "temp", "images", images[0].Name())), "images")
}

func TestOfficialConnectionRefresh(t *testing.T) {
	user := t.TempDir()
	t.Setenv("USERPROFILE", user)
	t.Setenv("HOME", user)
	local := Local{"http://localhost:3100", "first", nil, filepath.Join(user, "Research")}
	for _, p := range Catalog {
		require.NoError(t, Refresh(p.ID, local))
		view, err := View(p.ID, local)
		require.NoError(t, err)
		require.Equal(t, "missing", view.Revision)
		if p.ID == "generate-image" {
			require.Equal(t, "gpt-image-2", view.Model)
			view.Model = "saved-image-model"
		}
		if p.ID == "web-research" {
			require.Empty(t, view.Model)
			view.Local = false
			view.URL = "https://example.org/v1"
			view.Key = "custom"
		}
		require.NoError(t, Save(p.ID, local, view))
	}
	local.Key = "second"
	for _, p := range Catalog {
		require.NoError(t, Refresh(p.ID, local))
		path, err := profilePath(p.ID)
		require.NoError(t, err)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var saved Profile
		require.NoError(t, json.Unmarshal(data, &saved))
		if p.ID == "web-research" {
			require.Equal(t, "custom", saved.Key)
			require.Equal(t, "https://example.org", saved.URL)
		} else {
			require.Equal(t, "second", saved.Key)
			require.Equal(t, "saved-image-model", saved.Model)
		}
	}
}
