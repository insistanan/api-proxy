package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/insights"
)

const insightsImageLimit = 10 << 20

var allowLocalInsightsImageDownload bool

func validateInsightsImageURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return nil, fmt.Errorf("生图结果缺少有效的图片 URL")
	}
	if allowLocalInsightsImageDownload {
		return parsed, nil
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return nil, fmt.Errorf("拒绝从内网或本机地址下载生图结果")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedImageAddr(addr) {
			return nil, fmt.Errorf("拒绝从内网或本机地址下载生图结果")
		}
		return parsed, nil
	}
	return parsed, nil
}

func isBlockedImageAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified()
}

func downloadInsightsImage(ctx context.Context, rawURL string) ([]byte, error) {
	if _, err := validateInsightsImageURL(rawURL); err != nil {
		return nil, err
	}
	baseClient, err := httpclient.GetManager().GetClient(httpclient.ClientOptions{Timeout: time.Minute})
	if err != nil {
		return nil, err
	}
	transport, ok := baseClient.Transport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("生图下载传输层不可用")
	}
	cloned := transport.Clone()
	if !allowLocalInsightsImageDownload {
		dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		cloned.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if isBlockedImageAddr(ip) {
					return nil, fmt.Errorf("拒绝从内网或本机地址下载生图结果")
				}
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("无法解析生图下载地址")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		}
	}
	client := &http.Client{
		Transport: cloned,
		Timeout:   time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("生图下载重定向次数过多")
			}
			_, err := validateInsightsImageURL(req.URL.String())
			return err
		},
	}
	download, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(download)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载图片返回 %d", response.StatusCode)
	}
	return httpclient.ReadLimitedBody(response.Body, response.ContentLength, insightsImageLimit)
}

type insightsImageWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
	err    error
}

func (w *insightsImageWriter) Header() http.Header { return w.header }
func (w *insightsImageWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *insightsImageWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.body.Len()+len(data) > 16<<20 {
		w.err = fmt.Errorf("生图响应超过 16 MB")
		return 0, w.err
	}
	return w.body.Write(data)
}

func (a *app) insightsImageCaller(ctx context.Context, prompt string) (insights.ImageResult, error) {
	var result insights.ImageResult
	body, err := json.Marshal(map[string]any{"prompt": prompt, "n": 1, "size": "1024x1024", "response_format": "b64_json"})
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v1/images/generations", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "api-proxy-insights")
	request.Header.Set("Authorization", "Bearer "+a.infra.envCfg.Current().ProxyAccessKey)
	writer := &insightsImageWriter{header: make(http.Header)}
	common.ServeInternal(a.infra.engine, writer, request)
	if writer.err != nil {
		return result, writer.err
	}
	if writer.status < 200 || writer.status >= 300 {
		return result, fmt.Errorf("生图网关返回 %d: %s", writer.status, string(writer.body.Bytes()[:min(writer.body.Len(), 1000)]))
	}
	var response struct {
		Data []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(writer.body.Bytes(), &response); err != nil {
		return result, fmt.Errorf("解析生图结果失败: %w", err)
	}
	if len(response.Data) != 1 {
		return result, fmt.Errorf("生图结果应包含一张图片")
	}
	image := response.Data[0]
	if image.B64 != "" {
		if base64.StdEncoding.DecodedLen(len(image.B64)) > insightsImageLimit {
			return result, fmt.Errorf("图片超过 10 MB")
		}
		result.Data, err = base64.StdEncoding.DecodeString(image.B64)
		if err != nil {
			return result, fmt.Errorf("图片 Base64 无效: %w", err)
		}
	} else if strings.HasPrefix(image.URL, "https://") || strings.HasPrefix(image.URL, "http://") {
		result.Data, err = downloadInsightsImage(ctx, image.URL)
		if err != nil {
			return result, err
		}
	} else {
		return result, fmt.Errorf("生图结果缺少有效的图片数据或 URL")
	}
	result.MIME = http.DetectContentType(result.Data)
	if result.MIME != "image/png" && result.MIME != "image/jpeg" && result.MIME != "image/webp" && result.MIME != "image/gif" {
		return insights.ImageResult{}, fmt.Errorf("不支持的图片格式 %s", result.MIME)
	}
	return result, nil
}
