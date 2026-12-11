package upstreamreq

import (
	"regexp"
	"testing"
)

func TestBuildUpstreamURL_VersionSuffix(t *testing.T) {
	pattern := regexp.MustCompile(`/v\d+[a-z]*$`)
	for _, suffix := range []string{"", "/", "/v", "/v1", "/v123beta", "/v2alpha", "/v1a2", "/v1Beta", "/v١", "/v1é", "/v1\n", "/x/v2", "/v1?x", "/v1/", "/v1#", "/v1/#"} {
		base := "https://example.test" + suffix
		trimmed := base
		skip := len(trimmed) > 0 && trimmed[len(trimmed)-1] == '#'
		if skip {
			trimmed = trimmed[:len(trimmed)-1]
		}
		if len(trimmed) > 0 && trimmed[len(trimmed)-1] == '/' {
			trimmed = trimmed[:len(trimmed)-1]
		}
		want := trimmed + "/v1/messages"
		if skip || pattern.MatchString(trimmed) {
			want = trimmed + "/messages"
		}
		if got := BuildUpstreamURL(base, "/v1", "//messages"); got != want {
			t.Errorf("%q: got %q, want %q", base, got, want)
		}
		if got := BuildUpstreamURL(base, "/v1", "/messages", true); got != base {
			t.Errorf("full URL changed: got %q, want %q", got, base)
		}
	}
}

func BenchmarkBuildUpstreamURL(b *testing.B) {
	for _, base := range []string{"https://example.test", "https://example.test/v1beta"} {
		b.Run(base, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				BuildUpstreamURL(base, "/v1", "/messages")
			}
		})
	}
}
