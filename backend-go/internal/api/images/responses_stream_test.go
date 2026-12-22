package images

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters/toimages"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
)

type notifiedImagesResponseWriter struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
	once    sync.Once
}

func (writer *notifiedImagesResponseWriter) Flush() {
	writer.ResponseRecorder.Flush()
	writer.once.Do(func() { close(writer.flushed) })
}

func notifyImagesFlush(c *gin.Context, recorder *httptest.ResponseRecorder) <-chan struct{} {
	writer := &notifiedImagesResponseWriter{ResponseRecorder: recorder, flushed: make(chan struct{})}
	wrapped, _ := gin.CreateTestContext(writer)
	c.Writer = wrapped.Writer
	return writer.flushed
}

func imageStreamContext() (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	return c, recorder
}

func completedImageStream(base64 string) string {
	item := fmt.Sprintf(`{"id":"image-1","type":"image_generation_call","status":"completed","result":"%s","output_format":"png"}`, base64)
	return "event: response.output_item.done\r\ndata:" + `{"type":"response.output_item.done","item":` + item + "}\r\n\r\n" +
		"event: response.completed\ndata: " + `{"type":"response.completed","response":{"status":"completed","created_at":123,"output":[` + item + "]}}\n\n"
}

func TestResponsesStreamLargeImageIsPreservedAndDeduplicated(t *testing.T) {
	// 超过 Scanner 默认 64KB 上限，也超过普通文本事件大小。
	base64 := strings.Repeat("AQID", 256*1024)
	c, recorder := imageStreamContext()
	_, err := convertResponsesImageStream(c, strings.NewReader(completedImageStream(base64)), make(http.Header), "/images/generations", true, 4*1024*1024)
	require.NoError(t, err)
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: image_generation.completed"))
	require.NotContains(t, recorder.Body.String(), "response.completed")
	require.NotContains(t, recorder.Body.String(), "image_generation_call")
	raw := strings.TrimSpace(strings.SplitN(recorder.Body.String(), "data: ", 2)[1])
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(raw), &payload))
	require.Equal(t, base64, payload["b64_json"])
}

func TestResponsesStreamConvertsPreviewAndReportsTruncation(t *testing.T) {
	c, recorder := imageStreamContext()
	stream := "event: response.image_generation_call.partial_image\ndata: " +
		`{"type":"response.image_generation_call.partial_image","partial_image_b64":"AQID","partial_image_index":2}` + "\n\n"
	_, err := convertResponsesImageStream(c, strings.NewReader(stream), make(http.Header), "/images/edits", true, 1024*1024)
	require.ErrorContains(t, err, "未收到 response.completed")
	require.ErrorIs(t, err, codec.ErrStreamIncomplete)
	require.True(t, recorder.Flushed)
	require.Contains(t, recorder.Body.String(), "event: image_edit.partial_image")
	require.Contains(t, recorder.Body.String(), `"partial_image_index":2`)
	require.Contains(t, recorder.Body.String(), "event: error")
	require.NotContains(t, recorder.Body.String(), "partial_image_b64")
}

func TestResponsesStreamFailuresAreNotSuccessfulImages(t *testing.T) {
	for _, tc := range []struct{ event, data, reason string }{
		{"response.failed", `{"type":"response.failed","response":{"error":{"message":"上游生图失败"}}}`, "stream_error"},
		{"response.completed", `{"response":{"status":"completed","output":[{"type":"message"}]}}`, "empty_response"},
		{"response.completed", `{broken}`, "sse_invalid"},
		{"response.completed", `{"response":{"usage":false}}`, "sse_invalid"},
		{"response.completed", `{"response":{"status":"incomplete"}}`, "incomplete_response"},
		{"response.completed", `{"response":{"error":{"code":"insufficient_quota"},"status":"failed","usage":false}}`, "quota"},
		{"response.completed", `{"response":{"usage":false,"status":"failed","error":{"code":"insufficient_quota"}}}`, "quota"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			c, recorder := imageStreamContext()
			stream := "event: " + tc.event + "\ndata: " + tc.data + "\n\n"
			_, err := convertResponsesImageStream(c, strings.NewReader(stream), make(http.Header), "/images/generations", true, 1024*1024)
			require.Error(t, err)
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			require.NotContains(t, recorder.Body.String(), "image_generation.completed")
		})
	}
}

func TestImagesFailure_SeparatesBusinessErrorFromInvalidUsage(t *testing.T) {
	const failure = `{"type":"error","error":{"code":"insufficient_quota","message":"model is at capacity"},"usage":false}`
	for _, tc := range []struct {
		name, body, reason string
		responses          bool
	}{
		{"原生流", "data: " + failure + "\n\n", "quota", false},
		{"原生 JSON", failure, "quota", false},
		{"Responses JSON", failure, "quota", true},
		{"原生用量异常", "data: {\"type\":\"image_generation.completed\",\"usage\":false}\n\n", "sse_invalid", false},
		{"图片字段类型错误", `{"data":[{"b64_json":123}]}`, "invalid_response", false},
		{"空图片", `{"data":[{"b64_json":""}]}`, "invalid_response", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder := imageStreamContext()
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}
			env := &config.EnvConfig{MaxRequestBodySize: 1 << 20}
			var err error
			switch {
			case strings.HasPrefix(tc.body, "data: "):
				_, err = forwardNativeImageStream(c, resp, "/images/generations")
			case tc.responses:
				_, err = handleImagesResponsesSuccess(c, resp, env, "/images/generations", false)
			default:
				_, err = writeImagesJSONAsCompletedStream(c, resp, env, "/images/generations")
			}
			require.Error(t, err)
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			if tc.reason == "quota" {
				var usageErr *json.UnmarshalTypeError
				require.ErrorAs(t, err, &usageErr)
				_, retryable := providers.IsUpstreamStreamFailed(err)
				require.False(t, retryable)
			}
			require.Empty(t, recorder.Body.String())
		})
	}
}

func TestResponsesStreamCompletedOnlyAndMissingIDs(t *testing.T) {
	for _, stream := range []string{
		"event: response.completed\ndata: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"image_generation_call","result":"AQID"}]}}` + "\n\n",
		strings.ReplaceAll(completedImageStream("AQID"), `"id":"image-1",`, ""),
	} {
		c, recorder := imageStreamContext()
		_, err := convertResponsesImageStream(c, strings.NewReader(stream), make(http.Header), "/images/generations", true, 1024*1024)
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: image_generation.completed"))
	}
}

func TestResponsesStreamCanReturnNormalImagesJSON(t *testing.T) {
	c, recorder := imageStreamContext()
	_, err := convertResponsesImageStream(c, strings.NewReader(completedImageStream("AQID")), make(http.Header), "/images/generations", false, 1024*1024)
	require.NoError(t, err)
	var payload toimages.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	require.Equal(t, int64(123), payload.Created)
	require.Len(t, payload.Data, 1)
	require.Equal(t, "AQID", payload.Data[0].Base64)
	require.NotContains(t, recorder.Body.String(), "event:")
}

func TestResponsesStreamClientCloseAfterImageKeepsUsage(t *testing.T) {
	c, recorder := imageStreamContext()
	flushed := notifyImagesFlush(c, recorder)
	requestContext, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	c.Request = c.Request.WithContext(requestContext)
	base64 := strings.Repeat("AQID", 64*1024)
	item := fmt.Sprintf(`{"id":"image-1","type":"image_generation_call","status":"completed","result":"%s"}`, base64)
	reader, writer := io.Pipe()
	writeErr := make(chan error, 1)
	go func() {
		_, err := fmt.Fprintf(writer, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":%s}\n\n", item)
		writeErr <- err
	}()
	result := make(chan error, 1)
	var usage *types.Usage
	go func() {
		parsed, err := convertResponsesImageStream(c, reader, make(http.Header), "/images/generations", true, 4*1024*1024)
		usage = parsed
		result <- err
	}()
	select {
	case err := <-writeErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("图片事件没有写出")
	}
	completed := fmt.Sprintf("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"created_at\":123,\"usage\":{\"input_tokens\":9233,\"output_tokens\":702,\"input_tokens_details\":{\"cached_tokens\":4224}},\"output\":[%s]}}\n\n", item)
	_, err := io.WriteString(writer, completed)
	require.NoError(t, err)
	select {
	case <-flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("完整图片没有写出")
	}
	cancel()
	require.NoError(t, writer.Close())
	select {
	case err = <-result:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("客户端断开后没有完成上游读取")
	}
	require.NotNil(t, usage)
	require.Equal(t, 5009, usage.InputTokens)
	require.Equal(t, 702, usage.OutputTokens)
	require.Equal(t, 4224, usage.CacheReadInputTokens)
}

func TestImagesResponsesSuccessHandlesCompressedJSON(t *testing.T) {
	var body bytes.Buffer
	compressed := gzip.NewWriter(&body)
	_, err := compressed.Write([]byte(`{"status":"completed","created_at":123,"output":[{"type":"image_generation_call","result":"AQID","output_format":"png"}]}`))
	require.NoError(t, err)
	require.NoError(t, compressed.Close())
	c, recorder := imageStreamContext()
	_, err = handleImagesResponsesSuccess(c, &http.Response{
		Header: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}, "Content-Length": {"999"}},
		Body:   io.NopCloser(bytes.NewReader(body.Bytes())),
	}, &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, "/images/generations", false)
	require.NoError(t, err)
	require.Empty(t, recorder.Header().Get("Content-Encoding"))
	require.Empty(t, recorder.Header().Get("Content-Length"))
	require.Contains(t, recorder.Body.String(), `"b64_json":"AQID"`)
	require.NotContains(t, recorder.Body.String(), `"output"`)
}

func TestImagesResponsesSuccessDetectsTransportWithIncorrectHeaders(t *testing.T) {
	for _, example := range []struct {
		name        string
		contentType string
		body        string
	}{
		{"SSE 缺少类型", "application/json", completedImageStream("AQID")},
		{"JSON 被标成 SSE", "text/event-stream", ` {"status":"completed","output":[{"type":"image_generation_call","result":"AQID"}]}`},
	} {
		t.Run(example.name, func(t *testing.T) {
			c, recorder := imageStreamContext()
			_, err := handleImagesResponsesSuccess(c, &http.Response{
				Header: http.Header{"Content-Type": {example.contentType}},
				Body:   io.NopCloser(strings.NewReader(example.body)),
			}, &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, "/images/generations", true)
			require.NoError(t, err)
			require.Contains(t, recorder.Body.String(), "event: image_generation.completed")
			require.Contains(t, recorder.Body.String(), `"b64_json":"AQID"`)
		})
	}
}

type discardImagesResponseWriter struct{ headers http.Header }

func (writer *discardImagesResponseWriter) Header() http.Header { return writer.headers }
func (*discardImagesResponseWriter) WriteHeader(int)            {}
func (*discardImagesResponseWriter) Write(body []byte) (int, error) {
	return len(body), nil
}
func (*discardImagesResponseWriter) Flush() {}

// BenchmarkResponsesImageStream 不使用缓存全部输出的 ResponseRecorder，
// 以便分开观察转换本身的分配成本；数据含重复完成事件，覆盖大图片去重路径。
func BenchmarkResponsesImageStream(b *testing.B) {
	gin.SetMode(gin.TestMode)
	for _, size := range []int{1024 * 1024, 8 * 1024 * 1024} {
		b.Run(fmt.Sprintf("%dMiB", size/(1024*1024)), func(b *testing.B) {
			stream := completedImageStream(strings.Repeat("A", size))
			b.SetBytes(int64(len(stream)))
			b.ReportAllocs()
			b.ResetTimer()
			for index := 0; index < b.N; index++ {
				writer := &discardImagesResponseWriter{headers: make(http.Header)}
				c, _ := gin.CreateTestContext(writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
				if _, err := convertResponsesImageStream(c, strings.NewReader(stream), make(http.Header), "/images/generations", true, 16*1024*1024); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
