package sensitive

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

type credentialRule struct {
	name string
	find func(string) []credentialCandidate
	// gate 是规则的必要条件预筛：文本不含该规则必然依赖的结构时跳过整段
	// 正则扫描。只允许"拦截必无命中"的保守条件，不改变任何检测结果。
	gate func(text string) bool
}

type credentialCandidate struct {
	start int
	end   int
}

func (c credentialCandidate) extent() (int, int) { return c.start, c.end }

var (
	knownAPIKeyPattern          = regexp.MustCompile(`(?i)(?:\bsk-ant-[A-Za-z0-9_-]{16,}|\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{24,}|xai-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{30,}|A(?:KI|SI)A[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{12,}\.[A-Za-z0-9_-]{12,}\.[A-Za-z0-9_-]{12,})`)
	bearerTokenPattern          = regexp.MustCompile(`(?i)\bBearer[ \t]+([A-Za-z0-9._~+/=-]{16,})`)
	namedSecretPattern          = regexp.MustCompile(`(?im)(?:^|[\s,{;])["']?((?:password|passwd|secret|token|credential|private[_-]?key|api[_-]?key|access[_-]?key|access[_-]?token|client[_-]?secret|aws_secret_access_key))["']?\s*[:=]\s*["']?([^\s"',;}]{6,})`)
	privateKeyPattern           = regexp.MustCompile(`(?s)-----BEGIN (?:RSA |EC |DSA |OPENSSH )?PRIVATE KEY-----.*?-----END (?:RSA |EC |DSA |OPENSSH )?PRIVATE KEY-----`)
	connectionStringPattern     = regexp.MustCompile(`(?i)\b(?:https?|postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|rediss|amqp|amqps|mssql)://[^/\s:@]*:([^@\s/]+)@[^\s"']+`)
	connectionAssignmentPattern = regexp.MustCompile(`(?im)(?:^|[\s,{;])["']?(?:database_url|dsn|connection_string)["']?\s*[:=]\s*["']?([^\r\n"']{8,})`)
	connectionPasswordPattern   = regexp.MustCompile(`(?i)(?:password|pwd)\s*=\s*([^;\s"']{3,})`)
	qualifiedReferencePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)+$`)
	simpleIdentifierPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	environmentReferencePattern = regexp.MustCompile(`^(?:\$[A-Za-z_][A-Za-z0-9_]*|\$\{[A-Za-z_][A-Za-z0-9_]*\}|%[A-Za-z_][A-Za-z0-9_]*%)$`)
	windowsPathPattern          = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	uuidLikePattern             = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	ulidLikePattern             = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	numericIDPattern            = regexp.MustCompile(`^[0-9]{15,20}$`)
	hexIDPattern                = regexp.MustCompile(`(?i)^[0-9a-f]{16,64}$`)
	businessIDPrefixPattern     = regexp.MustCompile(`(?i)^(?:conv(?:ersation)?|session|message|msg|request|req|order|transaction|trace|user|task|run|job|event|correlation)[_-][a-z0-9_-]{4,}$`)
)

// CredentialDetector 检测文本中的凭据。它不自行决定审计、阻断或掩码，
// 来源策略由请求 Hook 统一执行。
type CredentialDetector struct {
	enabled bool
	rules   []credentialRule
}

var auditCredentialDetector = &CredentialDetector{enabled: true, rules: allCredentialRules()}

// 凭据字段名归一化用的替换表（统一处理 snake_case / kebab-case / 点号）。
// strings.Replacer 只读且可并发复用，避免每个候选都重建一次替换表。
var secretNameCompactor = strings.NewReplacer("_", "", "-", "", ".", "")
var auditCommandSecretPattern = regexp.MustCompile(`(?i)--(?:password|passwd|token|api[_-]?key|secret|access[_-]?token)(?:=|[ \t]+)["']?([^\s"';]+)`)

// RedactAuditText 用于日志、待确认展示和审计落库，不能用于计算命令授权身份。
func RedactAuditText(text string) string {
	return redactAuditText(text, false)
}

// RedactAuditContext 保留字节偏移，供命中窗口在隐藏邻近凭据后继续按原区间截取。
func RedactAuditContext(text string) string {
	return redactAuditText(text, true)
}

func redactAuditText(text string, preserveOffsets bool) string {
	return redactAuditRanges(text, AuditCredentialRanges(text), preserveOffsets)
}

// AuditCredentialRanges 仅返回审计凭据的合并区间，供有界缓存复用；不携带原文。
func AuditCredentialRanges(text string) []RedactionMatch {
	if text == "" {
		return nil
	}
	ranges := make([]credentialCandidate, 0)
	for _, match := range auditCredentialDetector.FindAll(text) {
		ranges = append(ranges, credentialCandidate{start: match.Start, end: match.End})
	}
	for _, index := range auditCommandSecretPattern.FindAllStringSubmatchIndex(text, -1) {
		ranges = append(ranges, credentialCandidate{start: index[2], end: index[3]})
	}
	if len(ranges) == 0 {
		return nil
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	merged := make([]RedactionMatch, 0, len(ranges))
	for index := 0; index < len(ranges); index++ {
		start, end := ranges[index].start, ranges[index].end
		for index+1 < len(ranges) && ranges[index+1].start <= end {
			index++
			if ranges[index].end > end {
				end = ranges[index].end
			}
		}
		merged = append(merged, RedactionMatch{Start: start, End: end})
	}
	return merged
}

// RedactAuditContextRanges 应用同一文本的审计区间，保留原字节偏移。
func RedactAuditContextRanges(text string, ranges []RedactionMatch) (string, error) {
	last := 0
	for _, span := range ranges {
		if span.Start < last || span.End > len(text) || span.Start >= span.End {
			return "", fmt.Errorf("审计脱敏区间与正文不一致")
		}
		last = span.End
	}
	return redactAuditRanges(text, ranges, true), nil
}

func redactAuditRanges(text string, ranges []RedactionMatch, preserveOffsets bool) string {
	if len(ranges) == 0 {
		return text
	}
	var builder strings.Builder
	last := 0
	for _, span := range ranges {
		start, end := span.Start, span.End
		builder.WriteString(text[last:start])
		if preserveOffsets {
			builder.WriteString(strings.Repeat("*", end-start))
		} else {
			builder.WriteString("[凭据已隐藏]")
		}
		last = end
	}
	builder.WriteString(text[last:])
	return builder.String()
}

func NewCredentialDetector(settings config.CredentialConfig) (*CredentialDetector, error) {
	if err := validateCredentialRules(settings.EnabledRules); err != nil {
		return nil, err
	}
	detector := &CredentialDetector{enabled: settings.Enabled}
	if !settings.Enabled {
		return detector, nil
	}
	detector.rules = selectDetectorRules(allCredentialRules(), settings.EnabledRules, func(rule credentialRule) string { return rule.name })
	return detector, nil
}

func (d *CredentialDetector) FindAll(text string) []RedactionMatch {
	if d == nil || !d.enabled || len(d.rules) == 0 || text == "" {
		return nil
	}
	var candidates []detectorHit[credentialCandidate]
	for _, rule := range d.rules {
		if rule.gate != nil && !rule.gate(text) {
			continue
		}
		for _, candidate := range rule.find(text) {
			if candidate.start < 0 || candidate.end > len(text) || candidate.start >= candidate.end {
				continue
			}
			if isCredentialPlaceholder(text[candidate.start:candidate.end]) {
				continue
			}
			if isFilteredCredentialCandidate(text, candidate.start, candidate.end, rule.name) {
				continue
			}
			candidates = append(candidates, detectorHit[credentialCandidate]{candidate, rule.name})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sortDetectorHits(candidates)

	matches := make([]RedactionMatch, 0, len(candidates))
	lastEnd := -1
	for _, hit := range candidates {
		candidate := hit.value
		if candidate.start < lastEnd {
			// 部分重叠也必须覆盖到末尾，不能因为前一规则先命中就漏掉剩余秘密。
			if candidate.end > lastEnd {
				previous := &matches[len(matches)-1]
				previous.End = candidate.end
				previous.Original = text[previous.Start:previous.End]
				lastEnd = candidate.end
			}
			continue
		}
		matches = append(matches, RedactionMatch{
			Type:     credentialPlaceholderType(hit.rule),
			Rule:     hit.rule,
			Original: text[candidate.start:candidate.end],
			Start:    candidate.start,
			End:      candidate.end,
		})
		lastEnd = candidate.end
	}
	return matches
}

// FindField 保留结构化键的语境；明确的凭据字段整体覆盖，避免引号、空格截断秘密，
// 但先排除路径、时间戳、版本号、占位符、UUID 等明显非秘密值，降低结构化 JSON 误报。
func (d *CredentialDetector) FindField(field, text string) []RedactionMatch {
	if d != nil && d.enabled && text != "" && isLikelySecretAssignmentName(field) &&
		reservedPlaceholderPattern.FindString(text) != text && !isNonSecretStructuredFieldValue(field, text) {
		for _, rule := range d.rules {
			if rule.name == config.CredentialRuleNamedSecret {
				return []RedactionMatch{{Type: credentialPlaceholderType(rule.name), Rule: rule.name, Original: text, Start: 0, End: len(text)}}
			}
		}
	}
	return d.FindAll(text)
}

func credentialPlaceholderType(rule string) string {
	switch rule {
	case config.CredentialRuleConnectionString:
		return "CONNECTION_STRING"
	case config.CredentialRulePrivateKey:
		return "PRIVATE_KEY"
	case config.CredentialRuleAPIKey:
		return "API_TOKEN"
	case config.CredentialRuleNamedSecret:
		return "SECRET"
	case config.CredentialRuleHighEntropy:
		return "TOKEN"
	default:
		return "CREDENTIAL"
	}
}

// IsCredentialFieldName 识别需要整体保留检测语境的结构化凭据值。
func IsCredentialFieldName(field string) bool {
	return isLikelySecretAssignmentName(field)
}

func validateCredentialRules(rules []string) error {
	return validateDetectorRules("凭据", rules, []string{
		config.CredentialRuleAPIKey,
		config.CredentialRuleNamedSecret,
		config.CredentialRulePrivateKey,
		config.CredentialRuleConnectionString,
		config.CredentialRuleHighEntropy,
	})
}

func allCredentialRules() []credentialRule {
	return []credentialRule{
		{name: config.CredentialRulePrivateKey, find: regexpCredentialCandidates(privateKeyPattern),
			gate: func(text string) bool { return strings.Contains(text, "BEGIN") }},
		{name: config.CredentialRuleConnectionString, find: findConnectionStringCandidates,
			gate: hasConnectionString},
		{name: config.CredentialRuleAPIKey, find: findAPIKeyCandidates},
		{name: config.CredentialRuleNamedSecret, find: findNamedSecretCandidates},
		{name: config.CredentialRuleHighEntropy, find: findHighEntropyCandidates},
	}
}

// hasColonOrEquals 是赋值型规则的必要条件预筛：
// 它们都要求 "key := value" 形态，无冒号与等号的文本必然无命中。
func hasColonOrEquals(text string) bool {
	return strings.IndexByte(text, ':') >= 0 || strings.IndexByte(text, '=') >= 0
}

func findAPIKeyCandidates(text string) []credentialCandidate {
	var result []credentialCandidate
	if hasKnownAPIKeyMarker(text) {
		result = regexpCredentialCandidates(knownAPIKeyPattern)(text)
		for _, index := range bearerTokenPattern.FindAllStringSubmatchIndex(text, -1) {
			if len(index) < 4 || index[2] < 0 {
				continue
			}
			result = append(result, credentialCandidate{start: index[2], end: index[3]})
		}
	}
	if vendorHits := embeddedVendorRules.findCandidates(text); len(vendorHits) > 0 {
		result = append(result, vendorHits...)
	}
	return result
}

func findConnectionStringCandidates(text string) []credentialCandidate {
	result := findURIConnectionStringCandidates(text)
	indices := connectionAssignmentPattern.FindAllStringSubmatchIndex(text, -1)
	for _, index := range indices {
		if len(index) < 4 || index[2] < 0 {
			continue
		}
		value := strings.TrimSpace(text[index[2]:index[3]])
		if !isLikelyConnectionSecret(value) {
			continue
		}
		start := index[2]
		end := index[3]
		for start < end && (text[start] == ' ' || text[start] == '\t') {
			start++
		}
		for end > start && (text[end-1] == ' ' || text[end-1] == '\t') {
			end--
		}
		result = append(result, credentialCandidate{start: start, end: end})
	}
	return result
}

func findURIConnectionStringCandidates(text string) []credentialCandidate {
	indices := connectionStringPattern.FindAllStringSubmatchIndex(text, -1)
	result := make([]credentialCandidate, 0, len(indices))
	for _, index := range indices {
		if len(index) < 4 || index[0] < 0 || index[2] < 0 {
			continue
		}
		password := text[index[2]:index[3]]
		if isCredentialPlaceholder(password) {
			continue
		}
		result = append(result, credentialCandidate{start: index[0], end: index[1]})
	}
	return result
}

func findNamedSecretCandidates(text string) []credentialCandidate {
	if !hasColonOrEquals(text) {
		return nil
	}
	if hasCaseFoldSpecials(text) {
		result := namedSecretCandidatesFromIndices(text, namedSecretPattern.FindAllStringSubmatchIndex(text, -1))
		if urlMatches := findURLQuerySecretCandidates(text); len(urlMatches) > 0 {
			result = append(result, urlMatches...)
		}
		return result
	}
	spans := scanNamedSecretAssignments(text)
	if len(spans) == 0 {
		return findURLQuerySecretCandidates(text)
	}
	result := make([]credentialCandidate, 0, len(spans))
	for _, span := range spans {
		result = appendFilteredNamedSecret(result, text, span.nameStart, span.nameEnd, span.valueStart, span.valueEnd)
	}
	if urlMatches := findURLQuerySecretCandidates(text); len(urlMatches) > 0 {
		result = append(result, urlMatches...)
	}
	return result
}

func namedSecretCandidatesFromIndices(text string, indices [][]int) []credentialCandidate {
	result := make([]credentialCandidate, 0, len(indices))
	for _, index := range indices {
		if len(index) < 6 || index[2] < 0 || index[4] < 0 {
			continue
		}
		result = appendFilteredNamedSecret(result, text, index[2], index[3], index[4], index[5])
	}
	return result
}

func appendFilteredNamedSecret(result []credentialCandidate, text string, nameStart, nameEnd, valueStart, valueEnd int) []credentialCandidate {
	name := text[nameStart:nameEnd]
	value := text[valueStart:valueEnd]
	quoted := valueStart > 0 && (text[valueStart-1] == '"' || text[valueStart-1] == '\'')
	if !quoted && isNextFieldAssignment(text, valueStart, value) {
		// 空值紧邻下一字段（如 UI_PASSWORD= UI_TOKEN=realSecret99）时跳过外层，
		// 仅保留下一字段自身若命中的命名凭据，避免漏检相邻真实凭据。
		for _, nested := range findNamedSecretCandidates(value) {
			result = append(result, credentialCandidate{start: valueStart + nested.start, end: valueStart + nested.end})
		}
		return result
	}
	if isNonSecretAssignmentValue(text, valueStart, valueEnd, quoted) {
		return result
	}
	if isLikelyNamedSecretValue(name, value, quoted) {
		result = append(result, credentialCandidate{start: valueStart, end: valueEnd})
	}
	return result
}

func regexpCredentialCandidates(pattern *regexp.Regexp) func(string) []credentialCandidate {
	return func(text string) []credentialCandidate {
		indices := pattern.FindAllStringIndex(text, -1)
		result := make([]credentialCandidate, 0, len(indices))
		for _, index := range indices {
			result = append(result, credentialCandidate{start: index[0], end: index[1]})
		}
		return result
	}
}

func findHighEntropyCandidates(text string) []credentialCandidate {
	if !hasColonOrEquals(text) {
		return nil
	}
	spans := scanHighEntropyAssignments(text)
	if len(spans) == 0 {
		return nil
	}
	result := make([]credentialCandidate, 0, len(spans))
	for _, span := range spans {
		name := text[span.nameStart:span.nameEnd]
		value := text[span.valueStart:span.valueEnd]
		quoted := span.valueStart > 0 && (text[span.valueStart-1] == '"' || text[span.valueStart-1] == '\'')
		if isNonSecretAssignmentValue(text, span.valueStart, span.valueEnd, quoted) {
			continue
		}
		if isLikelySecretAssignmentName(name) && isLikelySecretValue(value) {
			result = append(result, credentialCandidate{start: span.valueStart, end: span.valueEnd})
		}
	}
	return result
}

func isLikelyNamedSecretValue(name, value string, quoted bool) bool {
	trimmed := strings.Trim(strings.TrimSpace(value), "\"'")
	if len(trimmed) < 6 || isCredentialPlaceholder(trimmed) {
		return false
	}
	normalizedName := strings.ToLower(strings.TrimSpace(name))
	compactName := secretNameCompactor.Replace(normalizedName)
	// 值与键名相同（如 Go 字面量 credential: credential）是代码里的同名传参，不是秘密。
	if secretNameCompactor.Replace(strings.ToLower(trimmed)) == compactName {
		return false
	}
	weakName := compactName == "token" || compactName == "secret" || compactName == "credential"
	if weakName && isLikelyIdentifierValue(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(trimmed, "://") || strings.ContainsAny(trimmed, "()[]{}") {
		return false
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "./") ||
		strings.HasPrefix(trimmed, "../") || strings.HasPrefix(trimmed, "~/") ||
		windowsPathPattern.MatchString(trimmed) {
		return false
	}
	if qualifiedReferencePattern.MatchString(trimmed) {
		return false
	}
	if !quoted && simpleIdentifierPattern.MatchString(trimmed) && looksLikeCodeIdentifier(trimmed) {
		return false
	}
	switch lower {
	case "config", "settings", "environment", "undefined", "default", "true", "false",
		"string", "boolean", "number", "integer", "object", "unknown", "nullable":
		return false
	default:
		return true
	}
}

func isLikelyIdentifierValue(value string) bool {
	if uuidLikePattern.MatchString(value) || ulidLikePattern.MatchString(value) {
		return true
	}
	if numericIDPattern.MatchString(value) || hexIDPattern.MatchString(value) {
		return true
	}
	return businessIDPrefixPattern.MatchString(value)
}

// looksLikeCodeIdentifier 判断未加引号的值是否像代码标识符；含数字的值视为可能的凭据。
func looksLikeCodeIdentifier(value string) bool {
	hasLower, codeShape := false, false
	for index := 0; index < len(value); index++ {
		current := value[index]
		switch {
		case current >= '0' && current <= '9':
			return false
		case current == '_':
			codeShape = true
		case current >= 'a' && current <= 'z':
			hasLower = true
		case hasLower && current >= 'A' && current <= 'Z':
			codeShape = true
		}
	}
	return codeShape
}

func isLikelyConnectionSecret(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || isCredentialPlaceholder(trimmed) {
		return false
	}
	if len(findURIConnectionStringCandidates(trimmed)) > 0 {
		return true
	}
	match := connectionPasswordPattern.FindStringSubmatch(trimmed)
	return len(match) == 2 && !isCredentialPlaceholder(match[1])
}

var nonSecretAssignmentMarkers = [...]string{
	"commit", "checksum", "digest", "fingerprint", "etag", "build_id",
	"request_id", "trace_id", "span_id", "version", "revision",
}

var secretAssignmentMarkers = [...]string{
	"password", "passwd", "secret", "credential",
	"privatekey", "apikey", "accesskey",
	"clientsecret", "awssecretaccesskey", "encryptionkey", "signingkey",
}

func isClearlyNonSecretAssignmentName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	for _, marker := range nonSecretAssignmentMarkers {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	if normalized == "sha" || strings.HasPrefix(normalized, "sha_") || strings.HasSuffix(normalized, "_sha") {
		return true
	}
	return isNonSecretMetadataFieldWords(splitFieldWords(name))
}

// isLikelySecretAssignmentName 将高熵检测限制在有明确秘密语义的字段。
// 任意长随机字符串都可能是会话、消息或业务 ID，不能仅凭熵值判定为凭据。
func isLikelySecretAssignmentName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || isClearlyNonSecretAssignmentName(trimmed) {
		return false
	}
	normalized := strings.ToLower(trimmed)
	// 统一处理 snake_case、kebab-case、点号和驼峰字段名。
	compact := secretNameCompactor.Replace(normalized)
	for _, marker := range secretAssignmentMarkers {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	return isTokenCredentialName(compact)
}

// Token 用量、分词和耗时字段只扫描内容。复数形式也常用于用量，需有鉴权语义。
func isTokenCredentialName(compact string) bool {
	if !strings.Contains(compact, "token") {
		return false
	}
	// 保留带序号的凭据（如 GITHUB_TOKEN_2），统计字段按完整指标名识别。
	name := strings.TrimRight(compact, "0123456789")
	if strings.HasSuffix(name, "token") {
		for _, metric := range []string{"timetofirsttoken", "costpertoken", "pricepertoken", "timepertoken", "latencypertoken"} {
			if strings.HasSuffix(name, metric) {
				return false
			}
		}
		return true
	}
	for _, suffix := range []string{"tokenvalue", "tokenkey", "accesstokens", "refreshtokens", "authtokens", "apitokens", "sessiontokens", "bearertokens"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isLikelySecretValue(value string) bool {
	if len(value) < 24 || isCredentialPlaceholder(value) {
		return false
	}
	allHex := true
	var lower, upper, digit, symbol bool
	var counts [256]int
	for i := 0; i < len(value); i++ {
		ch := value[i]
		counts[ch]++
		switch {
		case ch >= 'a' && ch <= 'z':
			lower = true
		case ch >= 'A' && ch <= 'Z':
			upper = true
		case ch >= '0' && ch <= '9':
			digit = true
		default:
			symbol = true
		}
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			allHex = false
		}
	}
	classes := 0
	if lower {
		classes++
	}
	if upper {
		classes++
	}
	if digit {
		classes++
	}
	if symbol {
		classes++
	}
	if allHex || classes < 3 {
		return false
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
	return entropy >= 4.0
}

func isCredentialPlaceholder(value string) bool {
	trimmed := strings.Trim(strings.TrimSpace(value), "\"'")
	lower := strings.ToLower(trimmed)
	if trimmed == "" || reservedPlaceholderPattern.FindString(trimmed) == trimmed {
		return true
	}
	if environmentReferencePattern.MatchString(trimmed) || strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
		return true
	}
	switch lower {
	case "null", "none", "redacted", "changeme", "change-me", "example", "placeholder", "password", "secret", "your-api-key-here":
		return true
	}
	return strings.Trim(trimmed, "*xX-_") == ""
}
