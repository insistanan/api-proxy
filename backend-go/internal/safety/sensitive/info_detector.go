package sensitive

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
)

// InfoMatch 描述一次敏感信息命中及其掩码结果。
type InfoMatch struct {
	Rule        string `json:"rule"`
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
	Start       int    `json:"start"`
	End         int    `json:"end"`
}

// FindField 让依赖邻近提示词的规则看见 JSON 字段名，返回偏移仍相对值本身；
// 仅在命中位置落入前向语境窗口时局部拼接字段前缀，避免复制整段正文。
// IsSensitiveInfoFieldName 识别字段名本身已提供个人信息语境的结构化字段。
// JSON 数字无法改写为占位符，这类字段需要保留只读检测。
func IsSensitiveInfoFieldName(field string) bool {
	normalized := strings.ToLower(strings.TrimSpace(field))
	if normalized == "" {
		return false
	}
	compact := strings.NewReplacer("_", "", "-", "", ".", "").Replace(normalized)
	for _, marker := range []string{"phone", "mobile", "telephone", "tel", "email", "mail", "idcard"} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return false
}

func (d *InfoDetector) FindField(field, text string) []InfoMatch {
	if field == "" {
		return d.findAllWithPrefix("", text)
	}
	return d.findAllWithPrefix(field+"=", text)
}

type infoRule struct {
	name string
	find func(prefix, text string) []infoCandidate
	// gate 是规则的必要条件预筛：文本结构特征不满足时该规则必然无命中，
	// 跳过整段正则扫描。只允许"拦截必无命中"的保守条件，gate 放行仅代表
	// 需要跑正则，不改变任何检测结果。
	gate func(textFeatures) bool
}

type infoCandidate struct {
	start       int
	end         int
	replacement string
}

// textFeatures 是一次线性扫描收集的文本结构特征。五类敏感信息规则的命中
// 都依赖特定字符结构（'@' / 点分 / 冒号 / 连续数字），特征缺失时规则
// 必然无命中；在代码类文本上跳过整段正则的收益远大于这一遍字符统计。
type textFeatures struct {
	hasAt       bool // 含 '@'（邮箱）
	hasDot      bool // 含 '.'（IPv4 点分四段）
	hasColon    bool // 含 ':'（IPv6 至少两个冒号）
	maxDigitRun int  // 最长纯数字连续块（手机号 11 位 / 身份证 17 位数字）
	maxCardRun  int  // 最长"数字与单空格/横线分组"块的数字个数（银行卡 13 位）
}

// scanTextFeatures 单遍扫描收集 textFeatures。maxCardRun 与银行卡正则的
// `[0-9](?:[ -]?[0-9]){12,18}` 对齐：分隔符必须夹在两个数字之间；连续
// 超长数字块同样计数，是否真正命中仍由正则判定（gate 只是必要条件）。
func scanTextFeatures(text string) textFeatures {
	var features textFeatures
	digitRun, cardRun := 0, 0
	flush := func() {
		if digitRun > features.maxDigitRun {
			features.maxDigitRun = digitRun
		}
		if cardRun > features.maxCardRun {
			features.maxCardRun = cardRun
		}
		digitRun, cardRun = 0, 0
	}
	for i := 0; i < len(text); i++ {
		value := text[i]
		switch {
		case value >= '0' && value <= '9':
			digitRun++
			cardRun++
		case (value == ' ' || value == '-') && i > 0 && i+1 < len(text) &&
			isASCIIDigit(text[i-1]) && isASCIIDigit(text[i+1]):
			// 数字间的单个空格/横线：银行卡分组分隔，数字块本身中断。
			features.maxDigitRun = max(features.maxDigitRun, digitRun)
			digitRun = 0
		case value == '@':
			features.hasAt = true
			flush()
		case value == '.':
			features.hasDot = true
			flush()
		case value == ':':
			features.hasColon = true
			flush()
		default:
			flush()
		}
	}
	flush()
	return features
}

func isASCIIDigit(value byte) bool {
	return value >= '0' && value <= '9'
}

// 银行卡号去分隔用的替换表：strings.Replacer 只读可并发复用，
// 避免每个候选都重建替换表。
var bankCardCompactor = strings.NewReplacer(" ", "", "-", "")

var (
	idCardPattern = regexp.MustCompile(`\b[1-9][0-9]{16}[0-9Xx]\b`)
	phonePattern  = regexp.MustCompile(`\b1[3-9][0-9]{9}\b`)

	// 仅凭 11 位数字无法区分手机号和设备号、工单号等业务编号；
	// 这些上下文词用于把手机号规则限制在有明确语义的场景。
	phoneContextPattern    = regexp.MustCompile(`(?i)(?:手机|手机号|电话|电话号码|联系电话|联系方式|(?:mobile|phone|telephone|tel|contact)\b|\+86\b)`)
	bankCardContextPattern = regexp.MustCompile(`(?i)(?:银行卡|信用卡|借记卡|卡号|银行卡号|bank[ _-]?card|credit[ _-]?card|debit[ _-]?card|card[ _-]?(?:no|number)\b)`)

	// versionHintPattern 匹配 IPv4 命中前文末尾的版本号语境词
	//（version/release/build/rev/revision，允许字母数字与 _-. 前缀，
	// 例如 appVersion、my-build），命中则按版本号放行。
	// RE2 不支持 lookbehind，因此对命中位置的前文窗口做锚定结尾匹配。
	versionHintPattern = regexp.MustCompile(`(?i)(?:^|[^0-9a-z.])[a-z0-9_.-]*(?:version|release|build|rev(?:ision)?)[\s:@=_-]*$`)

	// versionHintWindow 是版本号启发向前回看的字符窗口。
	versionHintWindow = 32
)

// extraNonPublicIPNets 是标准库判定方法覆盖不到、public 掩码范围下同样放行的
// 保留网段：本网段、运营商级 NAT、IETF 协议分配、文档示例、基准测试、6to4
// 中继、保留段与 IPv6 专用段。这些地址无个人定位价值，出现在代码与配置里是常态。
var extraNonPublicIPNets = mustParseCIDRs(
	"0.0.0.0/8",       // 本网段（RFC 791）
	"100.64.0.0/10",   // 运营商级 NAT（RFC 6598）
	"192.0.0.0/24",    // IETF 协议分配（RFC 6890）
	"192.0.2.0/24",    // 文档示例 TEST-NET-1（RFC 5737）
	"192.88.99.0/24",  // 6to4 中继（RFC 7526 已废弃）
	"198.18.0.0/15",   // 基准测试（RFC 2544）
	"198.51.100.0/24", // 文档示例 TEST-NET-2（RFC 5737）
	"203.0.113.0/24",  // 文档示例 TEST-NET-3（RFC 5737）
	"240.0.0.0/4",     // 保留段（RFC 1112；含受限广播地址）
	"2001:db8::/32",   // IPv6 文档示例（RFC 3849）
	"64:ff9b:1::/48",  // 本地 NAT64 翻译示例（RFC 8215）
	"100::/64",        // 丢弃前缀（RFC 6666）
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(fmt.Sprintf("解析保留网段 %s 失败: %v", cidr, err))
		}
		nets = append(nets, ipNet)
	}
	return nets
}

// InfoDetector 检测并掩码请求方向的敏感信息。
type InfoDetector struct {
	enabled bool
	rules   []infoRule
}

// NewInfoDetector 根据设置创建敏感信息检测器。
func NewInfoDetector(settings config.SensitiveInfoConfig) (*InfoDetector, error) {
	if err := validateInfoRules(settings.EnabledRules); err != nil {
		return nil, err
	}
	ipMaskScope, err := normalizeIPMaskScope(settings.IPMaskScope)
	if err != nil {
		return nil, err
	}
	detector := &InfoDetector{enabled: settings.Enabled}
	if !settings.Enabled {
		return detector, nil
	}

	detector.rules = selectDetectorRules(allInfoRules(ipMaskScope), settings.EnabledRules, func(rule infoRule) string { return rule.name })
	return detector, nil
}

// FindAll 返回按文本位置排序且不重叠的敏感信息命中。
func (d *InfoDetector) FindAll(text string) []InfoMatch {
	return d.findAllWithPrefix("", text)
}

func (d *InfoDetector) findAllWithPrefix(prefix, text string) []InfoMatch {
	if d == nil || !d.enabled || len(d.rules) == 0 || text == "" {
		return nil
	}

	features := scanTextFeatures(text)
	var candidates []detectorHit[infoCandidate]
	for _, rule := range d.rules {
		if rule.gate != nil && !rule.gate(features) {
			continue
		}
		for _, candidate := range rule.find(prefix, text) {
			candidates = append(candidates, detectorHit[infoCandidate]{candidate, rule.name})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sortDetectorHits(candidates)

	matches := make([]InfoMatch, 0, len(candidates))
	lastEnd := -1
	for _, hit := range candidates {
		candidate := hit.value
		if candidate.start < lastEnd {
			continue
		}
		matches = append(matches, InfoMatch{
			Rule:        hit.rule,
			Original:    text[candidate.start:candidate.end],
			Replacement: candidate.replacement,
			Start:       candidate.start,
			End:         candidate.end,
		})
		lastEnd = candidate.end
	}
	return matches
}

// Mask 掩码替换请求文本，并返回命中明细。
func (d *InfoDetector) Mask(text string) (string, []InfoMatch) {
	return maskDetectorHits(text, d.FindAll(text), func(match InfoMatch) (int, int, string) {
		return match.Start, match.End, match.Replacement
	})
}

func (c infoCandidate) extent() (int, int) { return c.start, c.end }

func validateInfoRules(rules []string) error {
	return validateDetectorRules("敏感信息", rules, []string{
		config.SensitiveInfoRulePhone,
		config.SensitiveInfoRuleIDCard,
		config.SensitiveInfoRuleEmail,
		config.SensitiveInfoRuleIPAddress,
		config.SensitiveInfoRuleBankCard,
	})
}

// normalizeIPMaskScope 归一化 IP 掩码范围：合法值原样返回，零值继续按 public
// 处理以兼容未填该字段的既有直接调用方，未知取值显式报错。
func normalizeIPMaskScope(scope string) (string, error) {
	switch scope {
	case config.SensitiveInfoIPMaskScopePublic, config.SensitiveInfoIPMaskScopeAll:
		return scope, nil
	case "":
		return config.SensitiveInfoIPMaskScopePublic, nil
	default:
		return "", fmt.Errorf("不支持的 IP 掩码范围 %q", scope)
	}
}

func allInfoRules(ipMaskScope string) []infoRule {
	return []infoRule{
		{
			name: config.SensitiveInfoRulePhone,
			find: findPhoneCandidates,
			gate: func(f textFeatures) bool { return f.maxDigitRun >= 11 },
		},
		{
			name: config.SensitiveInfoRuleIDCard,
			find: func(_ string, text string) []infoCandidate { return findIDCardCandidates(text) },
			// 身份证为 17 位数字 + 校验位（校验位可为 X），纯数字块不足 17 必无命中。
			gate: func(f textFeatures) bool { return f.maxDigitRun >= 17 },
		},
		{
			name: config.SensitiveInfoRuleEmail,
			find: func(_ string, text string) []infoCandidate { return findEmailCandidates(text) },
			gate: func(f textFeatures) bool { return f.hasAt },
		},
		{
			name: config.SensitiveInfoRuleIPAddress,
			find: func(prefix, text string) []infoCandidate {
				return findIPCandidates(prefix, text, ipMaskScope)
			},
			// IPv4 依赖点分四段、IPv6 依赖冒号，两者皆无时必无命中。
			gate: func(f textFeatures) bool { return f.hasDot || f.hasColon },
		},
		{
			name: config.SensitiveInfoRuleBankCard,
			find: findBankCardCandidates,
			gate: func(f textFeatures) bool { return f.maxCardRun >= 13 },
		},
	}
}

var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)

// findEmailCandidates 在邮箱正则之上排除两类 user@host 形式的非邮箱：
//   - URL userinfo：紧跟在 "://" 之后（ssh://git@github.com/、https://user@host/）；
//   - SCP 风格远端路径：域名后紧跟 ':' 与路径字符（git@github.com:foo/bar.git）。
//
// 只看这两种明确的语法结构，不按用户名（如 git）猜测。冒号后是空白、行尾、
// 非 ASCII 或其他标点时仍按邮箱处理，宁可多掩码也不漏过真实邮箱。
func findEmailCandidates(text string) []infoCandidate {
	indices := emailPattern.FindAllStringIndex(text, -1)
	candidates := make([]infoCandidate, 0, len(indices))
	for _, index := range indices {
		start, end := index[0], index[1]
		if start >= 3 && text[start-3:start] == "://" {
			continue
		}
		if end+1 < len(text) && text[end] == ':' && isSCPPathByte(text[end+1]) {
			continue
		}
		candidates = append(candidates, infoCandidate{
			start: start, end: end, replacement: maskEmail(text[start:end]),
		})
	}
	return candidates
}

// isSCPPathByte 判定 SCP 路径的首字符：字母、数字、'/'、'~'、'.'、'_'、'-'。
func isSCPPathByte(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		isASCIIDigit(value) ||
		value == '/' || value == '~' || value == '.' || value == '_' || value == '-'
}

func findPhoneCandidates(prefix, text string) []infoCandidate {
	indices := phonePattern.FindAllStringIndex(text, -1)
	candidates := make([]infoCandidate, 0, len(indices))
	for _, index := range indices {
		if !hasNearbyContextWithPrefix(prefix, text, index[0], index[1], phoneContextPattern, 48, 24) {
			continue
		}
		candidates = append(candidates, infoCandidate{
			start: index[0], end: index[1], replacement: maskPhone(text[index[0]:index[1]]),
		})
	}
	return candidates
}

// findBankCardCandidates 以数字串起点为锚点手写扫描，而不是用带 (?:^|[^0-9]) 与
// (?:[^0-9]|$) 的正则：后者会把两侧的分隔符一并吞掉，导致紧邻的下一张卡丢失
// 起点边界；并且只校验贪婪最长的一个候选，Luhn 失败后不会回退到更短的合法终点。
// 这里分隔符不参与匹配，每个起点从最长到最短尝试各终点，取第一个同时通过
// Luhn 与上下文校验的候选。
func findBankCardCandidates(prefix, text string) []infoCandidate {
	var candidates []infoCandidate
	for start := 0; start < len(text); start++ {
		if !isASCIIDigit(text[start]) || start > 0 && isASCIIDigit(text[start-1]) {
			continue
		}
		end, ok := matchBankCardAt(prefix, text, start)
		if !ok {
			continue
		}
		candidates = append(candidates, infoCandidate{
			start: start, end: end, replacement: "[MASKED_PII:bank_card]",
		})
		// text[end] 不是数字，循环自增后落在下一个可能的起点。
		start = end - 1
	}
	return candidates
}

const (
	bankCardMinDigits = 13
	bankCardMaxDigits = 19
)

// matchBankCardAt 要求 text[start] 是数字串起点。数字之间允许单个空格或横线，
// 候选终点之后不能紧跟数字。
func matchBankCardAt(prefix, text string, start int) (int, bool) {
	var ends [bankCardMaxDigits]int
	digits, pos := 0, start
	for digits < bankCardMaxDigits {
		pos++
		digits++
		ends[digits-1] = pos
		next := pos
		if next+1 < len(text) && (text[next] == ' ' || text[next] == '-') && isASCIIDigit(text[next+1]) {
			next++
		}
		if next >= len(text) || !isASCIIDigit(text[next]) {
			break
		}
		pos = next
	}
	for count := digits; count >= bankCardMinDigits; count-- {
		end := ends[count-1]
		if end < len(text) && isASCIIDigit(text[end]) {
			continue
		}
		if !validLuhn(bankCardCompactor.Replace(text[start:end])) {
			continue
		}
		if !hasNearbyContextWithPrefix(prefix, text, start, end, bankCardContextPattern, 48, 24) {
			continue
		}
		return end, true
	}
	return 0, false
}

func hasNearbyContextWithPrefix(prefix, text string, start, end int, pattern *regexp.Regexp, before, after int) bool {
	windowEnd := end + after
	if windowEnd > len(text) {
		windowEnd = len(text)
	}
	if prefix == "" || start >= before {
		windowStart := start - before
		if windowStart < 0 {
			windowStart = 0
		}
		return pattern.MatchString(text[windowStart:windowEnd])
	}
	need := before - start
	prefixStart := len(prefix) - need
	if prefixStart < 0 {
		prefixStart = 0
	}
	return pattern.MatchString(prefix[prefixStart:] + text[:windowEnd])
}

func validLuhn(value string) bool {
	if len(value) < 13 || len(value) > 19 {
		return false
	}
	sum := 0
	double := false
	for index := len(value) - 1; index >= 0; index-- {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
		digit := int(value[index] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return sum%10 == 0
}

func findIDCardCandidates(text string) []infoCandidate {
	indices := idCardPattern.FindAllStringIndex(text, -1)
	candidates := make([]infoCandidate, 0, len(indices))
	for _, index := range indices {
		original := text[index[0]:index[1]]
		if !validChineseIDCard(original) {
			continue
		}
		candidates = append(candidates, infoCandidate{
			start:       index[0],
			end:         index[1],
			replacement: "[MASKED_PII:id_card]",
		})
	}
	return candidates
}

func validChineseIDCard(value string) bool {
	if len(value) != 18 {
		return false
	}
	for index := 0; index < 17; index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	birthDate, err := time.Parse("20060102", value[6:14])
	if err != nil || birthDate.Year() < 1800 || birthDate.After(time.Now().UTC()) {
		return false
	}
	weights := [...]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	checks := "10X98765432"
	sum := 0
	for index, weight := range weights {
		sum += int(value[index]-'0') * weight
	}
	expected := checks[sum%11]
	actual := value[17]
	if actual == 'x' {
		actual = 'X'
	}
	return actual == expected
}

// findIPCandidates 查找文本中的 IP 地址候选。public 范围下跳过私网、保留、
// 文档与组播等无个人定位价值的地址；版本号语境中的四段数字视为版本号放行。
func findIPCandidates(prefix, text string, ipMaskScope string) []infoCandidate {
	maskAll := ipMaskScope == config.SensitiveInfoIPMaskScopeAll
	var candidates []infoCandidate
	for _, index := range findIPv4Spans(text) {
		if isPartOfLongerDottedNumber(text, index[0], index[1]) {
			continue
		}
		original := text[index[0]:index[1]]
		ip := net.ParseIP(original)
		if ip == nil {
			continue
		}
		if !maskAll && isNonPublicIP(ip) {
			continue
		}
		if hasVersionNumberHintWithPrefix(prefix, text, index[0]) {
			continue
		}
		candidates = append(candidates, infoCandidate{start: index[0], end: index[1], replacement: "[MASKED_PII:ip_address]"})
	}

	candidates = append(candidates, findIPv6Candidates(text, maskAll)...)
	return candidates
}

// isPartOfLongerDottedNumber 判断四段点分数字是否只是更长点分数字串（如 1.2.3.4.5）的一部分。
func isPartOfLongerDottedNumber(text string, start, end int) bool {
	if end+1 < len(text) && text[end] == '.' && isASCIIDigit(text[end+1]) {
		return true
	}
	return start >= 2 && text[start-1] == '.' && isASCIIDigit(text[start-2])
}

// findIPv6Candidates 以冒号为锚点手写扫描 IPv6 候选。
// 旧正则 (?i)[0-9a-f:][0-9a-f:.]*:[0-9a-f:.]* 会把每个"十六进制字符后
// 跟冒号"的位置都当成候选（"e:"、"0:"、"1:" 均命中），代码与英文文本上
// 候选数与文本长度成正比，且每个候选都要付一次 net.ParseIP；合法 IPv6
// 文本必然含至少两个冒号（完整形式 7 个、压缩形式含 "::"），因此这里先
// 按 [0-9A-Fa-f:.] 切出连续段，仅对段内冒号数 >= 2 的段做一次 ParseIP
// 精筛。有效候选集合与旧正则一致（合法 IPv6 必出现在整段内），无效候选
// 的产生量从"每个十六进制字符"降到"每段"。
func findIPv6Candidates(text string, maskAll bool) []infoCandidate {
	candidates := make([]infoCandidate, 0)
	segmentStart, colons := -1, 0
	for position := 0; position <= len(text); position++ {
		// 位置等于文本长度时，用哨兵冲刷最后一个未闭合的段。
		if position < len(text) && isIPv6ClassByte(text[position]) {
			if segmentStart < 0 {
				segmentStart = position
			}
			if text[position] == ':' {
				colons++
			}
			continue
		}
		if segmentStart >= 0 && colons >= 2 {
			original := text[segmentStart:position]
			// 形状快筛：合法 IPv6 要么是完整 8 组（恰好 7 个冒号），
			// 要么含压缩形式 "::"（含嵌入 IPv4 的表示同样满足）。
			// 这是充要的必要条件，只有满足时才付 net.ParseIP 的分配。
			if colons == 7 || strings.Contains(original, "::") {
				if ip := net.ParseIP(original); ip != nil && (maskAll || !isNonPublicIP(ip)) {
					candidates = append(candidates, infoCandidate{
						start: segmentStart, end: position, replacement: "[MASKED_PII:ip_address]",
					})
				}
			}
		}
		segmentStart, colons = -1, 0
	}
	return candidates
}

// isIPv6ClassByte 判定 IPv6 文本表示可能出现的字符（十六进制、冒号、嵌入
// IPv4 的点号）。
func isIPv6ClassByte(value byte) bool {
	return isASCIIDigit(value) ||
		value >= 'a' && value <= 'f' ||
		value >= 'A' && value <= 'F' ||
		value == ':' || value == '.'
}

// isNonPublicIP 判断地址是否属于私网、回环、链路本地、组播、未指定地址，
// 或 extraNonPublicIPNets 列出的保留网段。这些地址无法定位到具体个人。
func isNonPublicIP(ip net.IP) bool {
	return ip.IsPrivate() ||
		ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		containsIPNet(extraNonPublicIPNets, ip)
}

func containsIPNet(nets []*net.IPNet, ip net.IP) bool {
	for _, ipNet := range nets {
		if ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

// hasVersionNumberHintWithPrefix 判断 IPv4 命中位置之前是否紧跟版本号语境词。
// 只认高置信度关键词，不做语义猜测：宁可少放行，也不漏掉真实公网 IP 的掩码。
func hasVersionNumberHintWithPrefix(prefix, text string, matchStart int) bool {
	if prefix == "" || matchStart >= versionHintWindow {
		windowStart := matchStart - versionHintWindow
		if windowStart < 0 {
			windowStart = 0
		}
		return versionHintPattern.MatchString(text[windowStart:matchStart])
	}
	need := versionHintWindow - matchStart
	prefixStart := len(prefix) - need
	if prefixStart < 0 {
		prefixStart = 0
	}
	return versionHintPattern.MatchString(prefix[prefixStart:] + text[:matchStart])
}

func maskPhone(value string) string {
	return "[MASKED_PII:phone]"
}

func maskEmail(value string) string {
	return "[MASKED_PII:email]"
}
