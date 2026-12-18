package messages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

const patchUsageTestBody = `{"model":"claude-test","messages":[{"role":"user","content":"hello world, this is a test prompt"}]}`

func patchClaudeUsage(claudeResp *types.ClaudeResponse, requestBody []byte, preserveCompactionUsage bool, logEnabled bool) claudeUsageRewrite {
	return patchClaudeUsageWithEstimate(claudeResp, func() int {
		return tokenusage.EstimateRequestTokens(requestBody)
	}, preserveCompactionUsage, logEnabled)
}

func TestPatchClaudeUsageInjectsWhenMissing(t *testing.T) {
	resp := &types.ClaudeResponse{}
	rewrite := patchClaudeUsage(resp, []byte(patchUsageTestBody), false, false)
	require.False(t, !rewrite.injectUsage || rewrite.patchInput || rewrite.patchOutput || rewrite.clearCache, "缺失 usage 应只标记 injectUsage，得到 %+v", rewrite)
	require.False(t, resp.Usage == nil || resp.Usage.InputTokens <= 0, "缺失 usage 应写入本地估算，得到 %+v", resp.Usage)
}

func TestPatchClaudeUsagePatchesFakeValues(t *testing.T) {
	resp := &types.ClaudeResponse{Usage: &types.Usage{InputTokens: 1, OutputTokens: 0}}
	rewrite := patchClaudeUsage(resp, []byte(patchUsageTestBody), false, false)
	require.False(t, rewrite.injectUsage || !rewrite.patchInput || !rewrite.patchOutput, "虚假值应标记 patchInput 与 patchOutput，得到 %+v", rewrite)
	require.False(t, resp.Usage.InputTokens <= 1, "input_tokens 应被估算值替换，得到 %d", resp.Usage.InputTokens)
}

func TestPatchClaudeUsageKeepsInputWhenCacheTokensPresent(t *testing.T) {
	resp := &types.ClaudeResponse{Usage: &types.Usage{InputTokens: 0, OutputTokens: 50, CacheReadInputTokens: 1000}}
	rewrite := patchClaudeUsage(resp, []byte(patchUsageTestBody), false, false)
	require.False(t, rewrite.changed(), "有缓存 token 且 output 正常时不应改写，得到 %+v", rewrite)
	require.False(t, resp.Usage.InputTokens != 0 || resp.Usage.OutputTokens != 50, "usage 不应被修改，得到 %+v", resp.Usage)
}

func TestPatchClaudeUsageNormalValuesUntouched(t *testing.T) {
	resp := &types.ClaudeResponse{Usage: &types.Usage{InputTokens: 120, OutputTokens: 30}}
	rewrite := patchClaudeUsage(resp, []byte(patchUsageTestBody), false, false)
	require.Falsef(t, rewrite.changed() || resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 30, "正常 usage 不应改写，得到 rewrite=%+v usage=%+v", rewrite, resp.Usage)
}

func TestPatchClaudeUsagePreservesCompaction(t *testing.T) {
	nilResp := &types.ClaudeResponse{}
	if rewrite := patchClaudeUsage(nilResp, []byte(patchUsageTestBody), true, false); rewrite.changed() || nilResp.Usage != nil {
		t.Fatalf("压缩请求缺失 usage 时不应注入，得到 rewrite=%+v usage=%+v", rewrite, nilResp.Usage)
	}
	zeroResp := &types.ClaudeResponse{Usage: &types.Usage{}}
	if rewrite := patchClaudeUsage(zeroResp, []byte(patchUsageTestBody), true, false); rewrite.changed() || zeroResp.Usage.InputTokens != 0 || zeroResp.Usage.OutputTokens != 0 {
		t.Fatalf("压缩请求零值 usage 应原样保留，得到 rewrite=%+v usage=%+v", rewrite, zeroResp.Usage)
	}
}

func largeClaudeRequestBody() []byte {
	var sb strings.Builder
	sb.WriteString(`{"model":"claude-bench","messages":[`)
	for i := 0; i < 400; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"role":"user","content":[{"type":"text","text":"`)
		sb.WriteString(strings.Repeat("lorem ipsum dolor sit amet ", 40))
		sb.WriteString(`"}]}`)
	}
	sb.WriteString(`],"tools":[{"name":"t","description":"d","input_schema":{"type":"object"}}]}`)
	return []byte(sb.String())
}

func BenchmarkCacheModelUnmarshal(b *testing.B) {
	body := largeClaudeRequestBody()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var req types.ClaudeRequest
		if err := json.Unmarshal(body, &req); err != nil {
			b.Fatal(err)
		}
		if req.Model != "claude-bench" {
			b.Fatal(req.Model)
		}
	}
}

func BenchmarkCacheModelGJSON(b *testing.B) {
	body := largeClaudeRequestBody()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !gjson.ValidBytes(body) {
			b.Fatal("invalid")
		}
		if gjson.GetBytes(body, "model").String() != "claude-bench" {
			b.Fatal("model")
		}
	}
}
