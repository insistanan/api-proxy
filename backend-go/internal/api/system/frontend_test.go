package system

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/api/common"
)

func TestFrontend_EncodingAndFallback(t *testing.T) {
	const script = `console.log("sample")`
	var encoded bytes.Buffer
	writer := brotli.NewWriter(&encoded)
	_, err := writer.Write([]byte(script))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	router := common.NewRouter()
	router.Route("/api", func(r common.Router) {
		r.Route("/console", func(r common.Router) {
			r.Post("/v1/messages", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		})
	})
	ServeFrontend(router, fstest.MapFS{
		"frontend/dist/index.html":       {Data: []byte("home")},
		"frontend/dist/favicon.svg":      {Data: []byte("<svg/>")},
		"frontend/dist/fonts/test.woff2": {Data: []byte("font")},
		"frontend/dist/assets/app.js.br": {Data: encoded.Bytes()},
		"frontend/dist/assets/small.css": {Data: []byte("body{}")},
	})
	request := func(method, path, encoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Accept-Encoding", encoding)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range []struct {
		encoding   string
		compressed bool
	}{
		{"", false}, {"gzip, br", true}, {"BR;q=0.5", true}, {"br;q=0, *;q=1", false}, {"gzip, *", true}, {"br;q=bad", false},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := request(method, "/assets/app.js", tc.encoding)
			require.Equal(t, 200, rec.Code)
			require.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
			require.Equal(t, "application/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
			require.Contains(t, rec.Header().Get("Cache-Control"), "immutable")
			body := script
			if tc.compressed {
				require.Equal(t, "br", rec.Header().Get("Content-Encoding"))
				body = encoded.String()
			} else {
				require.Empty(t, rec.Header().Get("Content-Encoding"))
			}
			if method == http.MethodHead {
				body = ""
			}
			require.Equal(t, body, rec.Body.String(), "%s %q", method, tc.encoding)
		}
	}
	require.Equal(t, "<svg/>", request("GET", "/favicon.svg", "br").Body.String())
	require.Equal(t, "font", request("GET", "/fonts/test.woff2", "br").Body.String())
	require.Equal(t, 404, request("GET", "/fonts/missing.woff2", "br").Code)
	rec := request("GET", "/assets/small.css", "br")
	require.Equal(t, "body{}", rec.Body.String())
	require.Empty(t, rec.Header().Get("Content-Encoding"))
	require.Contains(t, rec.Header().Get("Cache-Control"), "immutable")
	missing := request("GET", "/assets/missing.js", "br")
	require.Equal(t, 404, missing.Code)
	require.NotContains(t, missing.Header().Get("Cache-Control"), "immutable")
	require.Equal(t, 404, request("GET", "/missing.js", "").Code)
	require.Equal(t, 404, request("POST", "/settings", "").Code)
	require.Equal(t, 405, request("GET", "/api/console/v1/messages", "").Code)
	for _, path := range []string{"/", "/index.html", "/settings", "/channels/messages"} {
		rec := request("GET", path, "br")
		require.Equal(t, "home", rec.Body.String())
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
	}
	for _, path := range []string{"/api", "/api/missing", "/api/console/missing", "/admin", "/admin/missing", "/v1", "/v1/missing", "/v1beta/missing"} {
		rec := request("GET", path, "br")
		require.Equal(t, 404, rec.Code, path)
		require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
		require.Contains(t, rec.Body.String(), "API endpoint not found")
	}
}
