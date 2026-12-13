package sensitive

import (
	"bytes"
	_ "embed"
	"fmt"
	"math"
	"math/bits"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

//go:embed rules/credentials.toml
var embeddedVendorRulesTOML []byte

type vendorRuleSetFile struct {
	Source  string           `toml:"source"`
	Version string           `toml:"version"`
	License string           `toml:"license"`
	Rules   []vendorRuleSpec `toml:"rules"`
}

type vendorRuleSpec struct {
	ID               string   `toml:"id"`
	Regex            string   `toml:"regex"`
	SecretGroup      int      `toml:"secret_group"`
	Entropy          float64  `toml:"entropy"`
	Keywords         []string `toml:"keywords"`
	AllowlistRegexes []string `toml:"allowlist_regexes"`
}

type compiledVendorRule struct {
	id          string
	pattern     *regexp.Regexp
	secretGroup int
	entropy     float64
	allowlist   []*regexp.Regexp
}

type vendorKeywordEntry struct {
	word    string
	ruleIdx uint16
}

// vendorRuleIndex 用 8 KiB 首双字节位图做 O(n) 单趟零分配预筛，
// 无凭据文本不会执行任何外部正则。
type vendorRuleIndex struct {
	version  string
	rules    []compiledVendorRule
	pairMask [1024]uint64
	buckets  map[uint16][]vendorKeywordEntry
}

var embeddedVendorRules = mustLoadEmbeddedVendorRules()

func mustLoadEmbeddedVendorRules() *vendorRuleIndex {
	var file vendorRuleSetFile
	dec := toml.NewDecoder(bytes.NewReader(embeddedVendorRulesTOML))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		panic(fmt.Sprintf("解析内置厂商凭据规则失败: %v", err))
	}
	if len(file.Rules) > 256 {
		panic(fmt.Sprintf("内置厂商凭据规则数量 %d 超出位图上限 256", len(file.Rules)))
	}
	idx := &vendorRuleIndex{
		version: file.Version,
		rules:   make([]compiledVendorRule, 0, len(file.Rules)),
		buckets: make(map[uint16][]vendorKeywordEntry, len(file.Rules)*2),
	}
	for _, spec := range file.Rules {
		re, err := regexp.Compile(spec.Regex)
		if err != nil {
			panic(fmt.Sprintf("编译内置厂商凭据规则 %s 失败: %v", spec.ID, err))
		}
		if spec.SecretGroup < 0 || spec.SecretGroup > re.NumSubexp() {
			panic(fmt.Sprintf("内置厂商凭据规则 %s 的 secret_group=%d 越界", spec.ID, spec.SecretGroup))
		}
		allowlist := make([]*regexp.Regexp, 0, len(spec.AllowlistRegexes))
		for _, expr := range spec.AllowlistRegexes {
			compiled, err := regexp.Compile(expr)
			if err != nil {
				panic(fmt.Sprintf("编译内置厂商凭据规则 %s 的 allowlist 失败: %v", spec.ID, err))
			}
			allowlist = append(allowlist, compiled)
		}
		ruleIdx := uint16(len(idx.rules))
		idx.rules = append(idx.rules, compiledVendorRule{
			id:          spec.ID,
			pattern:     re,
			secretGroup: spec.SecretGroup,
			entropy:     spec.Entropy,
			allowlist:   allowlist,
		})
		for _, kw := range spec.Keywords {
			lower := strings.ToLower(kw)
			if len(lower) < 2 {
				panic(fmt.Sprintf("内置厂商凭据规则 %s 包含过短关键词 %q", spec.ID, kw))
			}
			pair := uint16(lower[0])<<8 | uint16(lower[1])
			idx.pairMask[pair>>6] |= 1 << (pair & 63)
			idx.buckets[pair] = append(idx.buckets[pair], vendorKeywordEntry{
				word:    lower,
				ruleIdx: ruleIdx,
			})
		}
	}
	return idx
}

func (idx *vendorRuleIndex) findCandidates(text string) []credentialCandidate {
	if idx == nil || len(idx.rules) == 0 || len(text) < 3 {
		return nil
	}
	var triggered [4]uint64
	anyHit := false
	if hasCaseFoldSpecials(text) {
		for ruleIdx := range idx.rules {
			triggered[ruleIdx>>6] |= 1 << (ruleIdx & 63)
		}
		anyHit = true
	} else {
		limit := len(text) - 1
		for i := 0; i < limit; i++ {
			pair := uint16(lowerASCII(text[i]))<<8 | uint16(lowerASCII(text[i+1]))
			if idx.pairMask[pair>>6]&(1<<(pair&63)) == 0 {
				continue
			}
			for _, entry := range idx.buckets[pair] {
				wordIdx := entry.ruleIdx >> 6
				bit := uint64(1) << (entry.ruleIdx & 63)
				if triggered[wordIdx]&bit != 0 {
					continue
				}
				if matchFold(text, i, entry.word) {
					triggered[wordIdx] |= bit
					anyHit = true
				}
			}
		}
	}
	if !anyHit {
		return nil
	}

	var result []credentialCandidate
	for wordIdx, bitsVal := range triggered {
		for bitsVal != 0 {
			bitPos := bits.TrailingZeros64(bitsVal)
			bitsVal &= bitsVal - 1
			rule := &idx.rules[wordIdx*64+bitPos]
			result = appendVendorRuleMatches(result, rule, text)
		}
	}
	return result
}

func appendVendorRuleMatches(dst []credentialCandidate, rule *compiledVendorRule, text string) []credentialCandidate {
	group := rule.secretGroup
	indices := rule.pattern.FindAllStringSubmatchIndex(text, -1)
	for _, sub := range indices {
		startIdx := group * 2
		if startIdx+1 >= len(sub) || sub[startIdx] < 0 || sub[startIdx+1] <= sub[startIdx] {
			continue
		}
		start, end := sub[startIdx], sub[startIdx+1]
		secret := text[start:end]
		if rule.entropy > 0 && shannonEntropy(secret) < rule.entropy {
			continue
		}
		if matchesAnyRegexp(rule.allowlist, secret) {
			continue
		}
		dst = append(dst, credentialCandidate{start: start, end: end})
	}
	return dst
}

func matchesAnyRegexp(patterns []*regexp.Regexp, value string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(value) {
			return true
		}
	}
	return false
}

func shannonEntropy(value string) float64 {
	if len(value) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(value); i++ {
		counts[value[i]]++
	}
	entropy := 0.0
	length := float64(len(value))
	for _, count := range counts {
		if count == 0 {
			continue
		}
		probability := float64(count) / length
		entropy -= probability * math.Log2(probability)
	}
	return entropy
}
