package providers

import (
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/utils"

	"github.com/stretchr/testify/require"
)

// Error() 是日志与响应处理日志的入口，必须截断上游正文；
// Payload 仍保留完整正文，供容量判定与端点失败分类使用。
func TestUpstreamStreamFailedError_TruncatesDisplayedPayload(t *testing.T) {
	large := strings.Repeat("x", 60000)
	original := NewUpstreamStreamFailedError(false, large)

	failure, ok := IsUpstreamStreamFailed(original)
	require.True(t, ok, "应能识别为流内失败错误")
	require.False(t, failure.Payload != large, "Payload 必须保留完整正文供分类使用")
	message := original.Error()
	require.True(t, strings.HasPrefix(message, "upstream stream failed: "), "错误前缀不符: %q", message)
	require.False(t, len([]rune(message)) > len("upstream stream failed: ")+utils.ErrorPayloadLimit, "错误消息未截断，长度 %d", len(message))
	require.True(t, strings.HasSuffix(message, "..."), "截断的错误消息应以省略号结尾")
}

func TestUpstreamStreamFailedError_KeepsCapacityMessage(t *testing.T) {
	capacity := NewUpstreamStreamFailedError(true, strings.Repeat("y", 100))
	if got := capacity.Error(); got != "upstream stream failed: model at capacity" {
		t.Fatalf("容量错误的消息应保持稳定: %q", got)
	}
	if empty := NewUpstreamStreamFailedError(false, "").Error(); empty != "upstream stream failed" {
		t.Fatalf("空正文只保留前缀: %q", empty)
	}
}
