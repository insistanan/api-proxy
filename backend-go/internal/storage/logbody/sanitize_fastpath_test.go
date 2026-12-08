package logbody

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareBodyEscapedMediaAndUnchangedJSON(t *testing.T) {
	for _, body := range []string{
		`{"b64_\u006ason":"PRIVATE_IMAGE"}`,
		`{"image_url":"\u0064ata:image/png;base64,PRIVATEIMAGE"}`,
		`{"inline\u0044ata":{"data":"PRIVATE_IMAGE"}}`,
	} {
		got, _, _ := PrepareBody([]byte(body))
		require.NotContains(t, got, "PRIVATE_IMAGE")
		require.NotContains(t, got, "PRIVATEIMAGE")
		require.Contains(t, got, "omitted image")
	}
	plain := `{ "n":9007199254740993, "text":"hello <world>", "v":1.2300e+40 }`
	got, _, truncated := PrepareBody([]byte(plain))
	require.False(t, truncated)
	require.Equal(t, plain, got)
}

func BenchmarkPrepareBodyPlainHistory(b *testing.B) {
	body := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("history ", 65536) + `"}]}`)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		PrepareBody(body)
	}
}
