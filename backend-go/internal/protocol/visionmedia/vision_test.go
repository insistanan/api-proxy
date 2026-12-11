package visionmedia

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBase64Fingerprint_EncodingAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name, input, payload string
		valid                bool
	}{
		{"标准填充", "aGVsbG8=", "hello", true},
		{"无填充", "aGVsbG8", "hello", true},
		{"完整四字节组", "QUFB", "AAA", true},
		{"空白", "\u3000 aG\tVs\r\nbG8= \u3000", "hello", true},
		{"非严格填充位", "Zh==", "f", true},
		{"空载荷", " \r\n\t", "", false},
		{"非法字符", "aGVsbG8!", "", false},
		{"截断分组", "A", "", false},
		{"多余填充", "QQ===", "", false},
		{"填充后追加数据", "QQ==QQ==", "", false},
		{"分块边界后追加数据", strings.Repeat("QUFB", 255) + "QQ==QUFB", "", false},
		{"载荷内部不支持的空白", "aGVs\vbG8=", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := ""
			if tc.valid {
				sum := sha256.Sum256([]byte(tc.payload))
				want = "sha256:" + hex.EncodeToString(sum[:])
			}
			if got := base64Fingerprint(tc.input); got != want {
				t.Fatalf("fingerprint = %q, want %q", got, want)
			}
		})
	}
}

func TestBase64Fingerprint_ChunkBoundaries(t *testing.T) {
	for _, size := range []int{767, 768, 769, 3071, 3072, 3073, 65537} {
		payload := strings.Repeat("x", size)
		sum := sha256.Sum256([]byte(payload))
		want := "sha256:" + hex.EncodeToString(sum[:])
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
			input := encoding.EncodeToString([]byte(payload))
			if got := base64Fingerprint(input); got != want {
				t.Fatalf("size=%d fingerprint = %q, want %q", size, got, want)
			}
			if got := base64Fingerprint(input + "!"); got != "" {
				t.Fatalf("size=%d 不应接受末尾损坏的载荷: %q", size, got)
			}
		}
	}
}

func TestExtractImageFingerprints(t *testing.T) {
	body := []byte(`{
		"messages":[{"content":[
			{"type":"image","source":{"type":"base64","data":"aGVsbG8="}},
			{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}},
			{"type":"image_url","image_url":{"url":"https://example.com/image.png"}}
		]}]
	}`)

	fingerprints := ExtractImageFingerprints(body)
	helloSum := sha256.Sum256([]byte("hello"))
	urlSum := sha256.Sum256([]byte("https://example.com/image.png"))
	wantImage := "sha256:" + hex.EncodeToString(helloSum[:])
	wantURL := "url-sha256:" + hex.EncodeToString(urlSum[:])

	require.False(t, len(fingerprints) != 2, "fingerprint count = %d, want 2: %#v", len(fingerprints), fingerprints)
	require.False(t, fingerprints[0] != wantImage || fingerprints[1] != wantURL, "fingerprints = %#v, want [%q %q]", fingerprints, wantImage, wantURL)
}

func TestImageFingerprinter_PreservesIdentityAcrossProtocolsAndChanges(t *testing.T) {
	var fingerprints ImageFingerprinter
	blocks := []any{
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": "aGVsbG8="}},
		map[string]any{"type": "input_image", "image_url": "data:image/png;base64,aGVsbG8="},
		map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "aGVsbG8="}},
	}
	before, err := json.Marshal(blocks)
	require.NoError(t, err)
	helloSum := sha256.Sum256([]byte("hello"))
	want := "sha256:" + hex.EncodeToString(helloSum[:])
	for _, block := range blocks {
		if got := fingerprints.ForBlock(block.(map[string]any)); got != want {
			t.Fatalf("跨协议指纹 = %q, want %q", got, want)
		}
	}
	got := fingerprints.FromValue(blocks)
	require.False(t, len(got) != 1 || got[0] != want, "同一图片未正确去重: %v", got)
	after, err := json.Marshal(blocks)
	require.NoError(t, err)
	require.False(t, string(before) != string(after), "计算指纹不能改写图片内容")
	// 相同字符串分别作为 URL 和内嵌载荷时，指纹域不能串用。
	urlSum := sha256.Sum256([]byte("aGVsbG8="))
	urlBlock := map[string]any{"type": "input_image", "image_url": "aGVsbG8="}
	if got := fingerprints.ForBlock(urlBlock); got != "url-sha256:"+hex.EncodeToString(urlSum[:]) {
		t.Fatalf("URL 错误复用了内嵌图片指纹: %q", got)
	}

	gemini := blocks[2].(map[string]any)
	inline := gemini["inlineData"].(map[string]any)
	inline["data"] = "d29ybGQ="
	worldSum := sha256.Sum256([]byte("world"))
	if got := fingerprints.ForBlock(gemini); got != "sha256:"+hex.EncodeToString(worldSum[:]) {
		t.Fatalf("块内容修改后复用了旧指纹: %q", got)
	}
	inline["data"] = "invalid!"
	for range 2 {
		if got := fingerprints.ForBlock(gemini); got != "" {
			t.Fatalf("无效图片不应产生指纹: %q", got)
		}
	}
}

func TestImageFingerprints_MultipleRepresentationsKeepLookupAndScanSemantics(t *testing.T) {
	hello := sha256.Sum256([]byte("hello"))
	world := sha256.Sum256([]byte("world"))
	remote := sha256.Sum256([]byte("https://example.test/image.png"))
	worldID := "sha256:" + hex.EncodeToString(world[:])
	remoteID := "url-sha256:" + hex.EncodeToString(remote[:])
	for _, tc := range []struct {
		name, inline, first string
		all                 []string
	}{
		{"有效首项", "aGVsbG8=", "sha256:" + hex.EncodeToString(hello[:]), []string{"sha256:" + hex.EncodeToString(hello[:]), worldID, remoteID}},
		{"空首项", "", "", []string{worldID, remoteID}},
		{"损坏首项", "invalid!", "", []string{worldID, remoteID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := map[string]any{
				"inlineData": map[string]any{"data": tc.inline},
				"type":       "image", "source": map[string]any{"type": "base64", "data": "d29ybGQ="},
				"fileData": map[string]any{"mimeType": "image/png", "fileUri": "https://example.test/image.png"},
			}
			var cache ImageFingerprinter
			require.Equal(t, tc.first, ImageFingerprintForBlock(block))
			require.Equal(t, tc.first, cache.ForBlock(block))
			require.Equal(t, tc.all, ExtractImageFingerprintsFromValue(block))
			require.Equal(t, tc.all, cache.FromValue(block))
		})
	}
}

func BenchmarkImageFingerprints(b *testing.B) {
	block := map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": strings.Repeat("QUFB", 1024)}}
	for _, cached := range []bool{false, true} {
		for _, tree := range []bool{false, true} {
			name := "block"
			if tree {
				name = "tree"
			}
			if cached {
				name += "_cached"
			}
			b.Run(name, func(b *testing.B) {
				var cache *ImageFingerprinter
				if cached {
					cache = &ImageFingerprinter{}
				}
				b.ReportAllocs()
				for b.Loop() {
					if tree {
						if len(cache.FromValue(block)) != 1 {
							b.Fatal("图片指纹缺失")
						}
					} else if cache.ForBlock(block) == "" {
						b.Fatal("图片指纹缺失")
					}
				}
			})
		}
	}
}

func TestImageConversion_PreservesPayloadReferencePriorityAndMediaType(t *testing.T) {
	for _, tc := range []struct {
		name, raw, uri, mime, data string
	}{
		{"Claude 内嵌", `{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"aGVsbG8="}}`, "data:image/jpeg;base64,aGVsbG8=", "image/jpeg", "aGVsbG8="},
		{"Responses 内嵌", `{"type":"input_image","data":"aGVsbG8="}`, "data:image/png;base64,aGVsbG8=", "image/png", "aGVsbG8="},
		{"Responses source", `{"type":"input_image","source":{"media_type":"image/webp","data":"aGVsbG8="}}`, "data:image/webp;base64,aGVsbG8=", "image/webp", "aGVsbG8="},
		{"URL 优先于 data", `{"type":"input_image","image_url":"data:image/gif;base64,d29ybGQ=","data":"aGVsbG8="}`, "data:image/gif;base64,d29ybGQ=", "image/gif", "d29ybGQ="},
		{"嵌套 URL 优先", `{"type":"input_image","image_url":{"url":"data:image/gif;base64,d29ybGQ="},"url":"data:image/png;base64,aGVsbG8="}`, "data:image/gif;base64,d29ybGQ=", "image/gif", "d29ybGQ="},
		{"媒体类型参数", `{"type":"input_image","media_type":"image/png;charset=utf-8","data":"aGVsbG8="}`, "data:image/png;charset=utf-8;base64,aGVsbG8=", "image/png;charset=utf-8", "aGVsbG8="},
		{"媒体类型带 base64", `{"type":"input_image","media_type":"image/png;base64;extra","data":"aGVsbG8="}`, "data:image/png;base64;extra;base64,aGVsbG8=", "image/png", "aGVsbG8="},
		{"媒体类型带逗号", `{"type":"input_image","media_type":"image/png,QUFB","data":"aGVsbG8="}`, "data:image/png,QUFB;base64,aGVsbG8=", "image/png", "QUFB;base64,aGVsbG8="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var block map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &block))
			typ := block["type"].(string)
			uri, ok := extractImageURL(block, typ)
			require.True(t, ok)
			require.Equal(t, tc.uri, uri)
			part, ok := ToGeminiImagePart(block, false)
			require.True(t, ok)
			require.NotNil(t, part.InlineData)
			require.Equal(t, tc.mime, part.InlineData.MimeType)
			require.Equal(t, tc.data, part.InlineData.Data)
			require.Equal(t, base64Fingerprint(tc.data), ImageFingerprintForBlock(block))
			require.Equal(t, ExtractImageFingerprints([]byte(tc.raw)), ExtractImageFingerprintsFromValue(block))
		})
	}
	remote := map[string]any{"type": "input_image", "image_url": "https://example.test/image.png"}
	_, ok := ToGeminiImagePart(remote, false)
	require.False(t, ok, "不能把不允许的远程 URL 静默转成文件引用")
	part, ok := ToGeminiImagePart(remote, true)
	require.True(t, ok)
	require.NotNil(t, part.FileData)
	require.Equal(t, remote["image_url"], part.FileData.FileURI)
	_, ok = ToGeminiImagePart(map[string]any{"type": "input_image"}, true)
	require.False(t, ok)
}

func BenchmarkToGeminiImagePart_InlinePayload(b *testing.B) {
	block := map[string]any{"type": "input_image", "data": strings.Repeat("QUFB", 256<<10)}
	b.ReportAllocs()
	for b.Loop() {
		part, ok := ToGeminiImagePart(block, false)
		if !ok || part.InlineData == nil {
			b.Fatal("内嵌图片转换失败")
		}
	}
}

// TestParseImageDataURL 固定 data URL 解析的行为契约：
// 收敛前 utils/providers/converters 三处实现的判定规则在此逐条锁定。
func TestParseImageDataURL(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		wantMIME  string
		wantData  string
		wantParse bool
	}{
		{"标准 base64 data URL", "data:image/jpeg;base64,aGVsbG8=", "image/jpeg", "aGVsbG8=", true},
		{"头部无 mediaType 时填默认值", "data:;base64,aGVsbG8=", DefaultImageMediaType, "aGVsbG8=", true},
		{"头部完全为空时填默认值", "data:,aGVsbG8=", DefaultImageMediaType, "aGVsbG8=", true},
		{"带附加参数时剥离 base64 之后内容", "data:image/webp;charset=utf-8;base64,aGVsbG8=", "image/webp;charset=utf-8", "aGVsbG8=", true},
		{"非 base64 编码仍按逗号切分", "data:image/svg+xml,%3Csvg%2F%3E", "image/svg+xml", "%3Csvg%2F%3E", true},
		{"非 data 前缀不解析", "https://example.com/a.png", "", "", false},
		{"缺少逗号不解析", "data:image/png;base64", "", "", false},
		{"载荷为空不解析", "data:image/png;base64,", "", "", false},
		{"空串不解析", "", "", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mime, data, ok := ParseImageDataURL(tc.url)
			require.False(t, ok != tc.wantParse, "ok = %v, want %v", ok, tc.wantParse)
			require.False(t, mime != tc.wantMIME, "mediaType = %q, want %q", mime, tc.wantMIME)
			require.False(t, data != tc.wantData, "data = %q, want %q", data, tc.wantData)
		})
	}
}
