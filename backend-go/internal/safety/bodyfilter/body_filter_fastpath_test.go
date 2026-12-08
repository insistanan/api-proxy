package bodyfilter

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrivateParamFilterEscapedUnderscore(t *testing.T) {
	got, modified, removed := FilterPrivateParams([]byte(`{"nested":{"\u005fsecret":"value","safe":9007199254740993}}`))
	require.True(t, modified)
	require.Equal(t, []string{"_secret"}, removed)
	require.JSONEq(t, `{"nested":{"safe":9007199254740993}}`, string(got))
}

func BenchmarkPrivateParamFilterPlainHistory(b *testing.B) {
	body := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("history ", 65536) + `"}]}`)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		FilterPrivateParams(body)
	}
}
