package proxycore

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func historyImageBody(t *testing.T) []byte {
	t.Helper()
	rng := rand.New(rand.NewSource(7))
	img := image.NewNRGBA(image.Rect(0, 0, 2400, 1600))
	for y := 0; y < 1600; y++ {
		for x := 0; x < 2400; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(rng.Intn(256)), G: uint8(x / 10), B: uint8(y / 7), A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}))
	block := map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(buf.Bytes())}}
	msg := map[string]any{"role": "user", "content": []any{block}}
	body, err := json.Marshal(map[string]any{"messages": []any{msg, msg}})
	require.NoError(t, err)
	return body
}

func TestCompressHistoryImagesRewritesFinalRequest(t *testing.T) {
	tests := []struct {
		name        string
		kind        scheduler.ChannelKind
		contentType string
		wantShrunk  bool
	}{
		{"缩小历史图片并同步长度", scheduler.ChannelKindMessages, "application/json", true},
		{"生图入口不改写", scheduler.ChannelKindImages, "application/json", false},
		{"非 JSON 不改写", scheduler.ChannelKindMessages, "multipart/form-data; boundary=x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := historyImageBody(t)
			req, err := http.NewRequest(http.MethodPost, "https://upstream.example/v1/messages", nil)
			require.NoError(t, err)
			req.Header.Set("Content-Type", tt.contentType)
			upstreamreq.SetBufferedBody(req, original)
			req.ContentLength = int64(len(original))

			require.NoError(t, compressHistoryImages(tt.kind, "Messages", req))

			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			if tt.wantShrunk {
				require.Less(t, len(sent), len(original)*3/4)
				require.Equal(t, int64(len(sent)), req.ContentLength)
				require.NotNil(t, req.GetBody)
				replayBody, err := req.GetBody()
				require.NoError(t, err)
				replay, err := io.ReadAll(replayBody)
				require.NoError(t, err)
				require.Equal(t, sent, replay)
			} else {
				require.Equal(t, original, sent)
				require.Equal(t, int64(len(original)), req.ContentLength)
			}
		})
	}
}
