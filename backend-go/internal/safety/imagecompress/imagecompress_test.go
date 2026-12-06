package imagecompress

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func noisyImage(w, h int, alpha uint8) *image.NRGBA {
	rng := rand.New(rand.NewSource(1))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x/4 + rng.Intn(40)), G: uint8(y/4 + rng.Intn(40)), B: uint8(rng.Intn(256)), A: alpha})
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image, quality int) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}))
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func encodePNG(t *testing.T, img image.Image) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func decodeConfig(t *testing.T, data string) image.Config {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data)
	require.NoError(t, err)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	require.NoError(t, err)
	return cfg
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return out
}

func parse(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	return payload
}

func TestCompressHistoryShapes(t *testing.T) {
	big := encodeJPEG(t, noisyImage(2400, 1600, 255), 98)
	text := map[string]any{"type": "text", "text": "hi"}

	tests := []struct {
		name  string
		build func(image string) map[string]any
		pick  func(p map[string]any, index int) (mime, data string)
	}{
		{
			name: "Claude 顶层图片与 tool_result 内嵌图",
			build: func(image string) map[string]any {
				src := func() map[string]any {
					return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": image}}
				}
				return map[string]any{"messages": []any{
					map[string]any{"role": "user", "content": []any{src()}},
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "content": []any{text, src()}}}},
					map[string]any{"role": "user", "content": []any{src()}},
				}}
			},
			pick: func(p map[string]any, index int) (string, string) {
				msg := p["messages"].([]any)[index].(map[string]any)["content"].([]any)[0].(map[string]any)
				if msg["type"] == "tool_result" {
					msg = msg["content"].([]any)[1].(map[string]any)
				}
				source := msg["source"].(map[string]any)
				return source["media_type"].(string), source["data"].(string)
			},
		},
		{
			name: "Responses data URL",
			build: func(image string) map[string]any {
				item := func() map[string]any {
					return map[string]any{"type": "message", "content": []any{map[string]any{"type": "input_image", "image_url": "data:image/jpeg;base64," + image}}}
				}
				return map[string]any{"input": []any{item(), item(), item()}}
			},
			pick: func(p map[string]any, index int) (string, string) {
				url := p["input"].([]any)[index].(map[string]any)["content"].([]any)[0].(map[string]any)["image_url"].(string)
				header, data, _ := strings.Cut(strings.TrimPrefix(url, "data:"), ",")
				return strings.TrimSuffix(header, ";base64"), data
			},
		},
		{
			name: "Chat image_url 对象",
			build: func(image string) map[string]any {
				msg := func() map[string]any {
					return map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64," + image}}}}
				}
				return map[string]any{"messages": []any{msg(), msg(), msg()}}
			},
			pick: func(p map[string]any, index int) (string, string) {
				url := p["messages"].([]any)[index].(map[string]any)["content"].([]any)[0].(map[string]any)["image_url"].(map[string]any)["url"].(string)
				header, data, _ := strings.Cut(strings.TrimPrefix(url, "data:"), ",")
				return strings.TrimSuffix(header, ";base64"), data
			},
		},
		{
			name: "Gemini inlineData 与 functionResponse.parts",
			build: func(image string) map[string]any {
				inline := func() map[string]any {
					return map[string]any{"inlineData": map[string]any{"mimeType": "image/jpeg", "data": image}}
				}
				return map[string]any{"contents": []any{
					map[string]any{"role": "user", "parts": []any{inline()}},
					map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"name": "f", "parts": []any{inline()}}}}},
					map[string]any{"role": "user", "parts": []any{inline()}},
				}}
			},
			pick: func(p map[string]any, index int) (string, string) {
				part := p["contents"].([]any)[index].(map[string]any)["parts"].([]any)[0].(map[string]any)
				if fr, ok := part["functionResponse"].(map[string]any); ok {
					part = fr["parts"].([]any)[0].(map[string]any)
				}
				inline := part["inlineData"].(map[string]any)
				return inline["mimeType"].(string), inline["data"].(string)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := mustJSON(t, tt.build(big))
			out, result, err := CompressHistory(body, 1568)
			require.NoError(t, err)
			require.Equal(t, 2, result.Shrunk)
			require.Zero(t, result.Failed)
			require.Less(t, len(out), len(body)/2)

			payload := parse(t, out)
			for _, index := range []int{0, 1} {
				mime, data := tt.pick(payload, index)
				require.Equal(t, "image/jpeg", mime)
				cfg := decodeConfig(t, data)
				require.LessOrEqual(t, max(cfg.Width, cfg.Height), 1568)
				require.Equal(t, 1568, max(cfg.Width, cfg.Height))
			}
			mime, data := tt.pick(payload, 2)
			require.Equal(t, "image/jpeg", mime)
			require.Equal(t, big, data, "最后一项必须保持原图")

			again, _, err := CompressHistory(body, 1568)
			require.NoError(t, err)
			require.Equal(t, out, again, "相同输入必须得到相同字节，否则每轮都会使缓存失效")
		})
	}
}

func TestCompressHistoryKeepsOriginal(t *testing.T) {
	smallJPEG := encodeJPEG(t, noisyImage(64, 64, 255), 90)
	translucent := encodePNG(t, noisyImage(900, 900, 128))
	tests := []struct {
		name       string
		image, mim string
		wantImages int
		wantFailed int
	}{
		{"小图不处理", smallJPEG, "image/jpeg", 1, 0},
		{"未缩放的透明 PNG 保持原样", translucent, "image/png", 1, 0},
		{"不支持的格式不计入", smallJPEG, "image/webp", 0, 0},
		{"损坏的 base64 显式计为失败", "!!!not-base64!!!", "image/png", 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := map[string]any{"role": "user", "content": []any{map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": tt.mim, "data": tt.image}}}}
			body := mustJSON(t, map[string]any{"messages": []any{msg, msg}})
			out, result, err := CompressHistory(body, 1568)
			require.NoError(t, err)
			require.Equal(t, body, out)
			require.Equal(t, tt.wantImages, result.Images)
			require.Equal(t, tt.wantFailed, result.Failed)
			require.Zero(t, result.Shrunk)
			if tt.wantFailed > 0 {
				require.Error(t, result.FirstError)
			}
		})
	}
}

func TestCompressHistoryTranslucentPNGStaysPNGWhenResized(t *testing.T) {
	big := encodePNG(t, noisyImage(2000, 1200, 128))
	msg := map[string]any{"role": "user", "content": []any{map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": big}}}}
	body := mustJSON(t, map[string]any{"messages": []any{msg, msg}})
	out, result, err := CompressHistory(body, 1000)
	require.NoError(t, err)
	require.Equal(t, 1, result.Shrunk)
	source := parse(t, out)["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["source"].(map[string]any)
	require.Equal(t, "image/png", source["media_type"])
	require.Equal(t, 1000, decodeConfig(t, source["data"].(string)).Width)
}

func TestCompressHistoryRejectsInvalidEdge(t *testing.T) {
	for _, edge := range []int{0, 100, 8192} {
		_, _, err := CompressHistory([]byte(`{}`), edge)
		require.Error(t, err)
	}
}

func TestCompressHistoryNoImagesReturnsSameBody(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`)
	out, result, err := CompressHistory(body, 1568)
	require.NoError(t, err)
	require.Equal(t, body, out)
	require.Zero(t, result.Images)
}

func BenchmarkCompressHistoryCached(b *testing.B) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, noisyImage(2400, 1600, 255), &jpeg.Options{Quality: 98})
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	msg := map[string]any{"role": "user", "content": []any{map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": data}}}}
	body, _ := json.Marshal(map[string]any{"messages": []any{msg, msg, msg, msg, msg}})
	if _, _, err := CompressHistory(body, 1568); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := CompressHistory(body, 1568); err != nil {
			b.Fatal(err)
		}
	}
}
