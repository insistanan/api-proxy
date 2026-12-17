package sensitive

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func BenchmarkMaskMatcherPrefilter(b *testing.B) {
	const first = "example-value-0000"
	for _, count := range []int{1, 1024} {
		originals := make(map[string]string, count)
		for i := range count {
			originals[fmt.Sprintf("example-value-%04d", i)] = fmt.Sprintf("replacement-%04d", i)
		}
		b.Run(fmt.Sprintf("build/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				newMaskMatcher(originals)
			}
		})
		miss := strings.Repeat("ordinary engineering examples ", 256)
		matcher := newMaskMatcher(originals)
		benchMatcherScan(b, "miss", count, matcher, miss)
		benchMatcherScan(b, "dense", count, matcher, strings.Repeat(first+" ", 128))
		benchMatcherScan(b, "embedded", count, matcher, strings.Repeat("item_"+first+"_suffix ", 128))

		originals["value-0000-tail"] = "overlap"
		intersect := newMaskMatcher(originals)
		const union = first + "-tail"
		spans := intersect.appendIdentifierMatches(union, 0, nil)
		if len(spans) != 1 || spans[0].Start != 0 || spans[0].End != len(union) {
			b.Fatal("相交原值未覆盖完整并集")
		}
		benchMatcherScan(b, "overlap", len(originals), intersect, strings.Repeat(union+" ", 128))

		delete(originals, "value-0000-tail")
		originals["xy"] = "short"
		short := newMaskMatcher(originals)
		if got, err := short.replace(first + " xy"); !short.hasShort || err != nil || got != "replacement-0000 short" {
			b.Fatal("含短原值时应旁路预筛并保留末尾命中")
		}
		benchMatcherScan(b, "short-miss", len(originals), short, miss)
		benchMatcherScan(b, "short-dense", len(originals), short, strings.Repeat(first+" xy ", 128))
	}
}

func benchMatcherScan(b *testing.B, name string, count int, matcher *maskMatcher, text string) {
	b.Helper()
	direct := *matcher
	direct.hasShort = true // 复用同一棵 Trie，旁路四字节预筛。
	want, wantErr := direct.replace(text)
	spans := direct.appendIdentifierMatches(text, 0, nil)
	variants := []*maskMatcher{matcher}
	if !matcher.hasShort {
		variants = append(variants, &direct)
	}
	for _, variant := range variants {
		b.Run(fmt.Sprintf("%s/%d/filter=%t", name, count, !variant.hasShort), func(b *testing.B) {
			got, err := variant.replace(text)
			if want != got || !reflect.DeepEqual(wantErr, err) || !reflect.DeepEqual(spans, variant.appendIdentifierMatches(text, 0, nil)) {
				b.Fatal("预筛改变了命中区间或替换结果")
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				if _, err := variant.replace(text); err != nil {
					variant.appendIdentifierMatches(text, 0, nil)
				}
			}
		})
	}
}

func BenchmarkMaskOverlapping(b *testing.B) {
	text := "file prefix0123456789abcdef_suffix.txt tail"
	start := strings.Index(text, "0123456789abcdef")
	matches := []RedactionMatch{
		{Type: "API_TOKEN", Rule: "token", Original: text[start : start+16], Start: start, End: start + 16},
		{Type: "CUSTOM", Rule: "suffix", Original: "_suffix", Start: start + 16, End: start + 23},
	}
	vault := NewVault()
	for _, match := range matches {
		if _, err := vault.Mask(match.Original, []RedactionMatch{{Type: match.Type, Rule: match.Rule, Original: match.Original, Start: 0, End: len(match.Original)}}); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := vault.MaskOverlapping(text, matches); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		if _, err := vault.MaskOverlapping(text, matches); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMaskKnown(b *testing.B) {
	const original = "sk-test-0123456789abcdef"
	for _, scenario := range []string{"plain", "boundary", "placeholder", "embedded"} {
		b.Run(scenario, func(b *testing.B) {
			vault := NewVault()
			placeholder, err := vault.Mask(original, []RedactionMatch{{
				Type: "API_TOKEN", Rule: "api_key", Original: original, Start: 0, End: len(original),
			}})
			if err != nil {
				b.Fatal(err)
			}
			var text string
			switch scenario {
			case "plain":
				text = strings.Repeat("ordinary_variable = value; ", 256)
			case "boundary":
				text = strings.Repeat("token="+original+"; ", 64)
			case "placeholder":
				text = strings.Repeat("token="+placeholder+"; ", 64)
			case "embedded":
				text = strings.Repeat("prefix"+original+"_suffix.txt ", 64)
			}
			vault.MaskKnown(text)
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			b.ResetTimer()
			for b.Loop() {
				vault.MaskKnown(text)
			}
		})
	}
}
