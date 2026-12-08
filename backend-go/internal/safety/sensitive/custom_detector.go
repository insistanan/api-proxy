package sensitive

import (
	"regexp"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// CustomMatch 描述一次自定义规则命中。Original 只用于当前请求内完成替换，
// 调用方不得将其写入日志或错误响应。
type CustomMatch struct {
	Rule     string
	Type     string
	Original string
	Start    int
	End      int
}

type customRule struct {
	name    string
	typeTag string
	pattern *regexp.Regexp
	prefix  string
}

// CustomDetector 执行用户自定义的正则检测规则。它只负责检测，
// 命中后的可逆脱敏由请求 Hook 统一执行（走 Vault 占位符链路）。
// 仅在 sensitiveData.mode=mask 时被构造参与，block 模式不构造。
type CustomDetector struct {
	enabled bool
	rules   []customRule
}

// NewCustomDetector 根据设置编译自定义规则。配置合法性（类型前缀字符集、
// 正则可编译、去重）由 config.ValidateCustomRulesConfig 把关；此处再防御一次
// 正则编译，保证检测器永不持有半初始化状态。
func NewCustomDetector(settings config.CustomRulesConfig) (*CustomDetector, error) {
	detector := &CustomDetector{enabled: settings.Enabled}
	if !settings.Enabled {
		return detector, nil
	}
	for _, item := range settings.Rules {
		pattern, err := regexp.Compile(item.Pattern)
		if err != nil {
			return nil, err
		}
		prefix, _ := pattern.LiteralPrefix()
		detector.rules = append(detector.rules, customRule{
			name:    strings.TrimSpace(item.Name),
			typeTag: strings.TrimSpace(item.Type),
			pattern: pattern,
			prefix:  prefix,
		})
	}
	return detector, nil
}

// Enabled 返回自定义规则检测是否启用。
func (d *CustomDetector) Enabled() bool {
	return d != nil && d.enabled && len(d.rules) > 0
}

// FindAll 返回文本中全部自定义规则命中，按 (Start, 长度降序) 稳定排序，
// 同位置同长度时保持规则配置顺序。不同规则的命中区间可能互相重叠，
// 调用方在过滤放行字面量之后交给 Vault.MaskOverlapping，与其他检测器的原文命中统一处理。
// 仅整理自定义命中时可用 ResolveCustomOverlaps；Vault.Mask 本身仍拒绝重叠区间。
func (d *CustomDetector) FindAll(text string) []CustomMatch {
	if d == nil || !d.enabled || len(d.rules) == 0 || text == "" {
		return nil
	}
	matches := make([]CustomMatch, 0)
	var protected [][]int
	if strings.Contains(text, "MASKED_") {
		protected = reservedPlaceholderPattern.FindAllStringIndex(text, -1)
	}
	for _, rule := range d.rules {
		if rule.prefix != "" && !strings.Contains(text, rule.prefix) {
			continue
		}
		protectedIndex := 0
		for _, index := range rule.pattern.FindAllStringIndex(text, -1) {
			if index[0] == index[1] {
				continue // 空匹配无掩码意义
			}
			// 不再包装既有占位符。宽规则仅覆盖命中范围内仍为原文的部分。
			last := index[0]
			for protectedIndex < len(protected) && protected[protectedIndex][1] <= last {
				protectedIndex++
			}
			for _, span := range protected[protectedIndex:] {
				if span[0] >= index[1] {
					break
				}
				start, end := max(last, span[0]), min(index[1], span[1])
				if last < start {
					matches = append(matches, CustomMatch{Rule: rule.name, Type: rule.typeTag, Original: text[last:start], Start: last, End: start})
				}
				last = end
			}
			if last >= index[1] {
				continue
			}
			matches = append(matches, CustomMatch{
				Rule:     rule.name,
				Type:     rule.typeTag,
				Original: text[last:index[1]],
				Start:    last,
				End:      index[1],
			})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Start != matches[j].Start {
			return matches[i].Start < matches[j].Start
		}
		return matches[i].End > matches[j].End
	})
	return matches
}

// ResolveCustomOverlaps 把可能重叠或相接的命中整理成互不相接的区间序列，供 Vault.Mask 使用。
// 重叠或首尾相接的命中合并为一个区间，类型与规则名取先开始者（同起点取更长者，
// 仍相同时取配置靠前的规则，即输入顺序）；被完全包含的命中并入外层。
// 相接也要合并：两个占位符背靠背会被占位符校验视为粘连的同一个标识符而拒绝请求。
// 合并只扩大掩码范围到各命中的并集，任何规则命中过的字符都仍会被掩码。
func ResolveCustomOverlaps(matches []CustomMatch) []CustomMatch {
	if len(matches) < 2 {
		return matches
	}
	sorted := append([]CustomMatch(nil), matches...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End > sorted[j].End
	})
	resolved := make([]CustomMatch, 0, len(sorted))
	for _, match := range sorted {
		last := len(resolved) - 1
		if last < 0 || match.Start > resolved[last].End {
			resolved = append(resolved, match)
			continue
		}
		if match.End > resolved[last].End {
			resolved[last].Original += match.Original[resolved[last].End-match.Start:]
			resolved[last].End = match.End
		}
	}
	return resolved
}
