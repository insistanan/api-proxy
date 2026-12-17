package sensitive

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"insistanan/api-proxy/internal/infra/config"
)

// 本文件复用 magpie 的编程 Agent 误报过滤策略（ID 局部保护、代码字面量/路径/
// 行号/版本号/时间戳/技能名过滤、非凭据字段名排除、URL 密钥段识别），在保持
// 真实凭据与个人信息召回的同时降低源码、日志与 JSON 载荷中的误判。

var (
	fpUUIDExactPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	fpVersionPattern   = regexp.MustCompile(`^(?:[~^]|[<>=!~]=?|==)?[vV]?\d+(?:\.\d+)+(?:[-+._]?(?:(?i:alpha|beta|rc|pre|preview|post|dev|canary|next|nightly|snapshot|release|final|ga|stable|build|incubating)\d*|[abcmABCM]\d+|\d+))*$`)
	fpTimestampPattern = regexp.MustCompile(`^\d{4}-\d{1,2}-\d{1,2}[Tt]\d{1,2}(?::\d{1,2}){0,2}(?:\.\d+)?(?:[Zz]|[+-]\d{2}:?\d{2})?$`)
	fpLineRefPattern   = regexp.MustCompile(`^L?\d+(?:[-–:]L?\d+)*[.,;:]?$`)
	fpSkillSlugPattern = regexp.MustCompile(`^[a-z]+(?:-[a-z]+)+$`)
	fpIdentPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	fpEnvAssignPrefix  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

var fpSourceExtensions = map[string]bool{
	"go": true, "ts": true, "tsx": true, "mts": true, "cts": true, "js": true, "jsx": true, "mjs": true, "cjs": true,
	"py": true, "pyi": true, "rb": true, "rs": true, "java": true, "kt": true, "kts": true, "swift": true,
	"c": true, "h": true, "cc": true, "cpp": true, "cxx": true, "hpp": true, "hh": true, "m": true, "mm": true,
	"cs": true, "fs": true, "php": true, "scala": true, "dart": true, "lua": true, "zig": true, "nim": true,
	"ex": true, "exs": true, "erl": true, "hs": true, "ml": true, "clj": true, "r": true, "jl": true,
	"sh": true, "bash": true, "zsh": true, "fish": true, "ps1": true, "vue": true, "svelte": true, "astro": true,
	"md": true, "mdx": true, "rst": true, "sql": true, "proto": true, "graphql": true, "gradle": true,
	"html": true, "css": true, "scss": true, "less": true, "json": true, "jsonc": true, "yaml": true, "yml": true,
	"toml": true, "xml": true, "tf": true, "ipynb": true,
}

var fpPathRoots = [...]string{
	"Users", "home", "tmp", "private", "var", "etc", "run", "opt", "usr", "mnt", "Volumes", "root", "srv",
	"data", "workspace", "workspaces", "app", "Applications", "Library", "System", "proc", "dev", "sys", "nix",
}

var fpSecretWords = map[string]bool{
	"token": true, "tokens": true, "secret": true, "secrets": true, "password": true, "passwords": true,
	"passwd": true, "pwd": true, "key": true, "keys": true, "apikey": true, "credential": true, "credentials": true,
}

var fpNonSecretMetadataWords = map[string]bool{
	"page": true, "next": true, "cursor": true, "continuation": true,
	"csrf": true, "xsrf": true, "trace": true, "idempotency": true, "nonce": true,
	"hash": true, "digest": true, "checksum": true, "sha": true, "fingerprint": true, "etag": true,
	"commit": true, "revision": true, "rev": true, "build": true, "version": true,
	"expires": true, "expiry": true, "expire": true, "expired": true, "ttl": true, "timeout": true,
	"path": true, "dir": true, "directory": true, "filename": true, "url": true, "uri": true, "endpoint": true,
	"count": true, "limit": true, "max": true, "min": true, "length": true, "size": true, "header": true,
}

var fpNonSecretIDFieldWords = map[string]bool{
	"cache": true, "object": true, "blob": true, "file": true, "content": true,
	"partition": true, "shard": true, "bucket": true, "dedup": true, "dedupe": true,
	"lookup": true, "row": true, "sort": true, "span": true, "request": true, "sync": true,
}

var fpURLSecretQueryKeys = map[string]bool{
	"api_key": true, "apikey": true, "api-key": true,
	"access_token": true, "access-token": true, "auth_token": true, "auth-token": true,
	"client_secret": true, "client-secret": true, "private_key": true, "private-key": true,
	"x-api-key": true, "x-goog-api-key": true, "x-amz-signature": true, "x-amz-security-token": true,
}

// isInsideIDRun 判定 text[start:end] 是否落在一个后端 ID（UUID、>=32 位十六进制、
// 16-31 位短哈希摘要或计算机操作元素令牌）区间内。用于拦截手机号、银行卡、
// 身份证号等规则从 ID 局部子串中误切出命中。
func isInsideIDRun(text string, start, end int) bool {
	_, _, ok := idRunAround(text, start, end)
	return ok
}

// isFilteredCredentialCandidate 过滤明显属于后端 ID 局部子串、元素令牌、JSON 键名
// 或非凭据上下文 ID 的凭据候选。
func isFilteredCredentialCandidate(text string, start, end int, rule string) bool {
	if (rule == config.CredentialRuleNamedSecret || rule == config.CredentialRuleHighEntropy) &&
		isJSONFieldNameToken(text, start, end) {
		return true
	}
	l, r, ok := idRunAround(text, start, end)
	if !ok {
		return false
	}
	if start > l || end < r {
		return true
	}
	if isElementToken(text, l, r) {
		return true
	}
	switch rule {
	case config.CredentialRuleAPIKey, config.CredentialRulePrivateKey, config.CredentialRuleConnectionString:
		return false
	case config.CredentialRuleNamedSecret, config.CredentialRuleHighEntropy:
		if fpUUIDExactPattern.MatchString(text[l:r]) {
			return !isExplicitCredentialFieldAt(text, l)
		}
		if isDigestShaped(text[l:r]) && len(extractFieldWordsBefore(text, l)) > 0 {
			return !isExplicitCredentialFieldAt(text, l)
		}
		return false
	default:
		return false
	}
}

func idRunAround(text string, start, end int) (int, int, bool) {
	if start < 0 || end > len(text) || start >= end {
		return 0, 0, false
	}
	if l, r, ok := elementTokenAround(text, start, end); ok {
		return l, r, true
	}
	l, r := start, end
	for l > 0 && isHexOrHyphenByte(text[l-1]) {
		l--
	}
	for r < len(text) && isHexOrHyphenByte(text[r]) {
		r++
	}
	for l < r && text[l] == '-' {
		l++
	}
	for r > l && text[r-1] == '-' {
		r--
	}
	if start < l || end > r {
		return 0, 0, false
	}
	run := text[l:r]
	for i := 0; i < len(run); i++ {
		if !isHexOrHyphenByte(run[i]) {
			return 0, 0, false
		}
	}
	if !isIDShapedRun(run) {
		return 0, 0, false
	}
	if isDigestShaped(run) && ((l > 0 && isASCIIWordByte(text[l-1])) || (r < len(text) && isASCIIWordByte(text[r]))) {
		return 0, 0, false
	}
	return l, r, true
}

func isIDShapedRun(v string) bool {
	if fpUUIDExactPattern.MatchString(v) {
		return true
	}
	if len(v) >= 32 && !strings.ContainsRune(v, '-') {
		return true
	}
	return isDigestShaped(v)
}

func isDigestShaped(v string) bool {
	if len(v) < 16 || len(v) >= 32 {
		return false
	}
	var lower, upper, digits int
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'a' && c <= 'f':
			lower++
		case c >= 'A' && c <= 'F':
			upper++
		default:
			return false
		}
	}
	letters := lower + upper
	minEach := max(3, len(v)/8)
	return (lower == 0 || upper == 0) && letters >= minEach && digits >= minEach
}

func isElementToken(text string, start, end int) bool {
	tokEnd, ok := matchElementTokenAt(text, start)
	return ok && (end == start+9 || end == tokEnd)
}

// elementTokenAround 查找包含 text[start:end] 的完整元素令牌（s<8位小写十六进制>:<数字>
// 或在 element_token 字段下的 s<8位小写十六进制>）。
func elementTokenAround(text string, start, end int) (int, int, bool) {
	if tokEnd, ok := matchElementTokenAt(text, start); ok && end <= tokEnd {
		return start, tokEnd, true
	}
	pos := start
	for pos > 0 && isASCIIDigit(text[pos-1]) {
		pos--
	}
	if pos >= 10 && text[pos-1] == ':' {
		tokStart := pos - 10
		if tokEnd, ok := matchElementTokenAt(text, tokStart); ok && end <= tokEnd {
			return tokStart, tokEnd, true
		}
	}
	hexPos := start
	limit := max(0, start-9)
	for hexPos > limit && isLowerHexByte(text[hexPos-1]) {
		hexPos--
	}
	if hexPos > 0 && text[hexPos-1] == 's' {
		tokStart := hexPos - 1
		if tokEnd, ok := matchElementTokenAt(text, tokStart); ok && end <= tokEnd {
			return tokStart, tokEnd, true
		}
	}
	return 0, 0, false
}

func isLowerHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

// matchElementTokenAt 判断 text[at:] 起点是否为合法元素令牌，若是则返回令牌终点。
func matchElementTokenAt(text string, at int) (int, bool) {
	if at < 0 || at+9 > len(text) || text[at] != 's' || (at > 0 && isASCIIWordByte(text[at-1])) {
		return 0, false
	}
	for i := at + 1; i < at+9; i++ {
		if !isLowerHexByte(text[i]) {
			return 0, false
		}
	}
	stop := at + 9
	if stop < len(text) && text[stop] == ':' {
		i := stop + 1
		for i < len(text) && isASCIIDigit(text[i]) {
			i++
		}
		if i == stop+1 {
			return 0, false
		}
		stop = i
	}
	if stop < len(text) && isASCIIWordByte(text[stop]) {
		return 0, false
	}
	if stop > at+9 {
		return stop, true
	}
	if slices.Equal(extractFieldWordsBefore(text, at), []string{"element", "token"}) {
		return stop, true
	}
	return 0, false
}

func isJSONFieldNameToken(text string, start, end int) bool {
	if start == 0 || text[start-1] != '"' {
		return false
	}
	i := end
	if i < len(text) && text[i] == '\\' {
		i++
	}
	if i >= len(text) || text[i] != '"' {
		return false
	}
	i++
	for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
		i++
	}
	return i < len(text) && text[i] == ':'
}

func isHexOrHyphenByte(c byte) bool {
	return c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func extractFieldWordsBefore(text string, at int) []string {
	i := at
	for i > 0 && strings.IndexByte(" \t\"'\\", text[i-1]) >= 0 {
		i--
	}
	if i == 0 || (text[i-1] != ':' && text[i-1] != '=') {
		return nil
	}
	i--
	for i > 0 && strings.IndexByte(" \t\"'\\", text[i-1]) >= 0 {
		i--
	}
	end := i
	for i > 0 && (isASCIIWordByte(text[i-1]) || text[i-1] == '-' || text[i-1] == '.') {
		i--
	}
	if i == end {
		return nil
	}
	return splitFieldWords(text[i:end])
}

func splitFieldWords(name string) []string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == ' ' || r == '\t'
	})
	var words []string
	for _, part := range parts {
		start := 0
		for i := 1; i < len(part); i++ {
			prev, cur := part[i-1], part[i]
			if cur >= 'A' && cur <= 'Z' && (prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9') {
				words = append(words, strings.ToLower(part[start:i]))
				start = i
			}
		}
		if start < len(part) {
			words = append(words, strings.ToLower(part[start:]))
		}
	}
	return words
}

func isNonSecretMetadataFieldWords(words []string) bool {
	if len(words) == 0 {
		return false
	}
	switch words[len(words)-1] {
	case "id", "ids", "uuid", "guid", "at":
		return true
	}
	if slices.Equal(words, []string{"element", "token"}) {
		return true
	}
	for _, w := range words {
		if fpNonSecretMetadataWords[w] {
			return true
		}
	}
	return false
}

func isNonSecretIDFieldWords(words []string) bool {
	if isNonSecretMetadataFieldWords(words) {
		return true
	}
	for _, w := range words {
		if fpNonSecretIDFieldWords[w] {
			return true
		}
	}
	return false
}

func isExplicitCredentialFieldAt(text string, at int) bool {
	words := extractFieldWordsBefore(text, at)
	if len(words) == 0 || isNonSecretIDFieldWords(words) {
		return false
	}
	if len(words) == 1 && words[0] == "key" {
		return false
	}
	return true
}

// isNonSecretAssignmentValue 识别命名凭据赋值中常见的非秘密代码/运维字面量。
func isNonSecretAssignmentValue(text string, start, end int, quoted bool) bool {
	if start < 0 || end > len(text) || start >= end {
		return true
	}
	value := text[start:end]
	if value[0] == '=' {
		return true
	}
	if isFileFieldPrefix(text, start) || fpLineRefPattern.MatchString(value) {
		return true
	}
	if isPathValue(value) || fpVersionPattern.MatchString(value) || fpTimestampPattern.MatchString(value) {
		return true
	}
	if !quoted && isSkillName(text, start, end) {
		return true
	}
	if !quoted && isNextFieldAssignment(text, start, value) {
		return true
	}
	if !quoted && namesASecretIdentifier(value) {
		return true
	}
	return false
}

func isCodeLiteral(lower string) bool {
	switch lower {
	case "config", "settings", "environment", "undefined", "default", "true", "false",
		"string", "boolean", "number", "integer", "object", "unknown", "nullable":
		return true
	}
	return false
}

// isNonSecretStructuredFieldValue 保护结构化 JSON 字段免于 FindField 整段误杀，
// 如时间戳、版本号、路径、占位符、类型名、UUID、元素令牌或代码变量名。
func isNonSecretStructuredFieldValue(field, value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || isCredentialPlaceholder(trimmed) {
		return true
	}
	if isPathValue(trimmed) || fpVersionPattern.MatchString(trimmed) || fpTimestampPattern.MatchString(trimmed) || fpLineRefPattern.MatchString(trimmed) {
		return true
	}
	if fpUUIDExactPattern.MatchString(trimmed) || isElementToken(trimmed, 0, len(trimmed)) {
		return true
	}
	if namesASecretIdentifier(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	if isCodeLiteral(lower) {
		return true
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return !strings.Contains(trimmed, "@")
	}
	return secretNameCompactor.Replace(lower) == secretNameCompactor.Replace(strings.ToLower(strings.TrimSpace(field)))
}

func isFileFieldPrefix(text string, at int) bool {
	i := at
	for i > 0 && strings.IndexByte(" \t\"'\\", text[i-1]) >= 0 {
		i--
	}
	if i == 0 || (text[i-1] != ':' && text[i-1] != '=') {
		return false
	}
	i--
	for i > 0 && strings.IndexByte(" \t\"'\\", text[i-1]) >= 0 {
		i--
	}
	end := i
	for i > 0 && (isASCIIWordByte(text[i-1]) || text[i-1] == '.' || text[i-1] == '-') {
		i--
	}
	name := text[i:end]
	if name == "" {
		return false
	}
	if i > 0 && (text[i-1] == '/' || text[i-1] == '\\') {
		return true
	}
	dot := strings.LastIndexByte(name, '.')
	return dot > 0 && fpSourceExtensions[strings.ToLower(name[dot+1:])]
}

func isPathValue(v string) bool {
	if strings.ContainsAny(v, "+=") {
		return false
	}
	if windowsPathPattern.MatchString(v) {
		return true
	}
	for _, prefix := range []string{"~/", "./", "../"} {
		if strings.HasPrefix(v, prefix) && len(v) > len(prefix) {
			return true
		}
	}
	if !strings.HasPrefix(v, "/") {
		return false
	}
	first, rest, ok := strings.Cut(v[1:], "/")
	if !ok || rest == "" {
		return false
	}
	for _, root := range fpPathRoots {
		if first == root {
			return true
		}
	}
	return false
}

func isSkillName(text string, start, end int) bool {
	if start < 2 || text[start-1] != ':' || !fpSkillSlugPattern.MatchString(text[start:end]) {
		return false
	}
	if looksLikeRandomSlug(text[start:end]) {
		return false
	}
	i := start - 1
	for i > 0 && ((text[i-1] >= 'a' && text[i-1] <= 'z') || (text[i-1] >= '0' && text[i-1] <= '9') || text[i-1] == '-') {
		i--
	}
	return i < start-1 && (i == 0 || (!isASCIIWordByte(text[i-1]) && text[i-1] != '.')) && fpSkillSlugPattern.MatchString(text[i:start-1])
}

func looksLikeRandomSlug(slug string) bool {
	for _, part := range strings.Split(slug, "-") {
		if len(part) >= 16 {
			return true
		}
	}
	return false
}

func isNextFieldAssignment(text string, start int, value string) bool {
	if start == 0 || (text[start-1] != ' ' && text[start-1] != '\t') {
		return false
	}
	return fpEnvAssignPrefix.MatchString(value)
}

func namesASecretIdentifier(v string) bool {
	if !fpIdentPattern.MatchString(v) {
		return false
	}
	if strings.IndexFunc(v, unicode.IsDigit) >= 0 {
		return false
	}
	if !unicode.IsLower(rune(v[0])) && !strings.ContainsAny(v, "_.") {
		return false
	}
	words, named := 0, false
	for _, w := range splitFieldWords(v) {
		if strings.IndexFunc(w, unicode.IsLetter) < 0 {
			continue
		}
		words++
		if fpSecretWords[w] {
			named = true
		}
	}
	return words >= 2 && named
}

// isLinkByte 复用 magpie linkkey 边界定义：ASCII 可见字符且不含引号、括号与空白。
func isLinkByte(c byte) bool {
	return c < 0x80 && c > ' ' && strings.IndexByte("\"'`<>()[]{}", c) < 0
}

// findURLQuerySecretCandidates 提取 URL 查询串中明确凭据参数的值区间，
// 仅脱敏值本身而保留协议、主机与路径，避免把整条 URL 误伤或漏检查询串密钥。
func findURLQuerySecretCandidates(text string) []credentialCandidate {
	if !strings.Contains(text, "://") || !strings.Contains(text, "?") {
		return nil
	}
	var out []credentialCandidate
	for offset := 0; offset < len(text); {
		rel := strings.Index(text[offset:], "://")
		if rel < 0 {
			break
		}
		schemeEnd := offset + rel
		schemeStart := schemeEnd
		for schemeStart > offset && ((text[schemeStart-1] >= 'a' && text[schemeStart-1] <= 'z') || (text[schemeStart-1] >= 'A' && text[schemeStart-1] <= 'Z')) {
			schemeStart--
		}
		scheme := strings.ToLower(text[schemeStart:schemeEnd])
		linkEnd := schemeEnd + 3
		for linkEnd < len(text) && isLinkByte(text[linkEnd]) {
			linkEnd++
		}
		trimmedEnd := linkEnd
		for trimmedEnd > schemeEnd+3 && strings.IndexByte(".,;:", text[trimmedEnd-1]) >= 0 {
			trimmedEnd--
		}
		if scheme == "http" || scheme == "https" {
			link := text[schemeEnd+3 : trimmedEnd]
			if q := strings.IndexByte(link, '?'); q >= 0 {
				queryStart := schemeEnd + 3 + q + 1
				queryEnd := trimmedEnd
				if frag := strings.IndexByte(text[queryStart:queryEnd], '#'); frag >= 0 {
					queryEnd = queryStart + frag
				}
				for pos := queryStart; pos < queryEnd; {
					amp := strings.IndexByte(text[pos:queryEnd], '&')
					partEnd := queryEnd
					if amp >= 0 {
						partEnd = pos + amp
					}
					part := text[pos:partEnd]
					if eq := strings.IndexByte(part, '='); eq > 0 {
						key := strings.ToLower(part[:eq])
						valStart := pos + eq + 1
						valEnd := partEnd
						val := text[valStart:valEnd]
						if fpURLSecretQueryKeys[key] && isLikelyURLQuerySecret(val) {
							out = append(out, credentialCandidate{start: valStart, end: valEnd})
						}
					}
					pos = partEnd + 1
				}
			}
		}
		offset = linkEnd
	}
	return out
}

func isLikelyURLQuerySecret(value string) bool {
	if len(value) < 12 || isCredentialPlaceholder(value) || isLikelyIdentifierValue(value) {
		return false
	}
	if fpUUIDExactPattern.MatchString(value) || fpVersionPattern.MatchString(value) || fpTimestampPattern.MatchString(value) {
		return false
	}
	if namesASecretIdentifier(value) {
		return false
	}
	var hasLetter, hasDigit bool
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			hasLetter = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
	}
	return hasLetter && hasDigit && shannonEntropy(value) >= 3.0
}
