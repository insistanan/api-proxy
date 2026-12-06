package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestInsightsImage_UsesInProcessAuthAndValidatesImageData(t *testing.T) {
	allowLocalInsightsImageDownload = true
	t.Cleanup(func() { allowLocalInsightsImageDownload = false })
	png := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 32)...)
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"), "下载图片不能携带代理凭据")
		_, err := w.Write(png)
		require.NoError(t, err)
	}))
	defer download.Close()
	for _, tc := range []struct {
		name    string
		payload gin.H
		status  int
		ok      bool
	}{
		{"base64", gin.H{"data": []gin.H{{"b64_json": base64.StdEncoding.EncodeToString(png)}}}, 200, true},
		{"url", gin.H{"data": []gin.H{{"url": download.URL}}}, 200, true},
		{"bad-format", gin.H{"data": []gin.H{{"b64_json": base64.StdEncoding.EncodeToString([]byte("html"))}}}, 200, false},
		{"bad-base64", gin.H{"data": []gin.H{{"b64_json": "!!!"}}}, 200, false},
		{"empty", gin.H{"data": []gin.H{}}, 200, false},
		{"upstream-error", gin.H{"error": "生图失败"}, 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.POST("/v1/images/generations", func(c *gin.Context) {
				require.Equal(t, "Bearer test-image-key", c.GetHeader("Authorization"))
				require.Equal(t, "api-proxy-insights", c.GetHeader("User-Agent"))
				var input map[string]any
				require.NoError(t, c.ShouldBindJSON(&input))
				require.Equal(t, "画一只猫", input["prompt"])
				c.JSON(tc.status, tc.payload)
			})
			a := &app{engine: router, envCfg: &config.EnvConfig{ProxyAccessKey: "test-image-key"}}
			result, err := a.insightsImageCaller(context.Background(), "画一只猫")
			if tc.ok {
				require.NoError(t, err)
				require.Equal(t, "image/png", result.MIME)
				require.Equal(t, png, result.Data)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestInsightsImage_RejectsPrivateAndLoopbackURLs(t *testing.T) {
	allowLocalInsightsImageDownload = false
	for _, raw := range []string{
		"http://127.0.0.1/img.png",
		"http://localhost:8080/img.png",
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.1/img.png",
		"http://[::1]/img.png",
		"file:///etc/passwd",
	} {
		_, err := validateInsightsImageURL(raw)
		require.Error(t, err, raw)
	}
	_, err := validateInsightsImageURL("https://example.com/cat.png")
	require.NoError(t, err)
}
