package system

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/andybalholm/brotli"

	"insistanan/api-proxy/internal/api/common"
)

const frontendDir = "frontend/dist/"

// ServeFrontend 只给页面导航返回 SPA 入口，不用 HTML 掩盖资源或 API 错误。
func ServeFrontend(r common.Router, files fs.FS) {
	assets := serveAssets(files)
	for _, pattern := range []string{"/assets/*", "/fonts/*", "/favicon.svg"} {
		r.Get(pattern, assets)
		r.Head(pattern, assets)
	}

	index, err := fs.ReadFile(files, frontendDir+"index.html")
	if err != nil {
		slog.Error("[Web-资源] 读取管理台入口失败", "error", err)
	}
	serveIndex := func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		if err != nil {
			http.Error(w, "管理台资源不可用", http.StatusServiceUnavailable)
			return
		}
		http.ServeContent(w, req, "index.html", time.Time{}, bytes.NewReader(index))
	}
	r.Get("/", serveIndex)
	r.Head("/", serveIndex)
	r.Get("/index.html", serveIndex)
	r.Head("/index.html", serveIndex)
	r.NotFound(common.Handle(func(c *common.Context) {
		urlPath := c.Request.URL.Path
		prefix, _, _ := strings.Cut(strings.TrimPrefix(urlPath, "/"), "/")
		switch prefix {
		case "api", "admin", "v1", "v1beta":
			c.JSON(http.StatusNotFound, map[string]string{"error": "API endpoint not found", "path": urlPath, "message": "请求的API端点不存在"})
			return
		}
		if (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) || path.Ext(urlPath) != "" {
			http.NotFound(c.Writer, c.Request)
			return
		}
		serveIndex(c.Writer, c.Request)
	}))
}

func acceptsBrotli(header string) bool {
	wildcard := false
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		enabled := true
		for param := range strings.SplitSeq(params, ";") {
			key, val, ok := strings.Cut(strings.TrimSpace(param), "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				quality, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
				enabled = err == nil && quality > 0 && quality <= 1
			}
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "br":
			return enabled
		case "*":
			wildcard = enabled
		}
	}
	return wildcard
}

var compressedTypes = map[string]string{
	".js":   "application/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
}

func serveAssets(files fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !fs.ValidPath(name) || strings.HasSuffix(name, ".br") {
			http.NotFound(w, r)
			return
		}
		hashed := strings.HasPrefix(name, "assets/")
		contentType := compressedTypes[path.Ext(name)]
		fileName := frontendDir + name
		var file fs.File
		var err error
		if hashed && contentType != "" {
			file, err = files.Open(fileName + ".br")
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		compressed := file != nil
		if !compressed {
			file, err = files.Open(fileName)
		}
		if errors.Is(err, fs.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer func() {
			if err := file.Close(); err != nil {
				slog.Warn("[Web-资源] 关闭资源失败", "error", err)
			}
		}()
		info, err := file.Stat()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		if hashed {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		var source io.Reader = file
		if compressed {
			w.Header().Add("Vary", "Accept-Encoding")
			if acceptsBrotli(strings.Join(r.Header.Values("Accept-Encoding"), ",")) {
				w.Header().Set("Content-Encoding", "br")
				w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
			} else {
				source = brotli.NewReader(file)
			}
		}
		// 直接发送的文件由标准库处理 Range 和 HEAD；流式解压不支持按字节定位。
		if seeker, ok := source.(io.ReadSeeker); ok {
			http.ServeContent(w, r, name, info.ModTime(), seeker)
			return
		}
		if r.Method == http.MethodHead {
			return
		}
		if _, err := io.Copy(w, source); err != nil {
			slog.Error("[Web-资源] 静态资源交付失败", "error", err)
			panic(http.ErrAbortHandler)
		}
	}
}
