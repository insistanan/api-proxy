package sensitive

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
)

var reservedPlaceholderPattern = regexp.MustCompile(`\bMASKED_[A-Z0-9_]+_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)\b`)

const maxPlaceholderBytes = 256

// 密钥状态随映射库实例存活；请求持有固定状态，不受配置热切换影响。
type placeholderKeyState struct {
	store *MappingStore
	once  sync.Once
	key   []byte
	err   error
}

// 显式使用内存模式的 Vault 共用进程密钥，保持跨请求占位符稳定。
var memoryPlaceholderState placeholderKeyState

// RedactionMatch 是可逆脱敏使用的统一命中区间。Original 必须与 Text 的对应
// 字节区间完全一致；调用方不得记录该字段。
type RedactionMatch struct {
	Type     string
	Rule     string
	Original string
	Start    int
	End      int
}

func (v *Vault) setError(err error) {
	v.mu.Lock()
	if v.err == nil {
		v.err = err
	}
	v.mu.Unlock()
}

// Vault 保存单次请求的明文与占位符映射。Vault 只能挂在请求上下文中，
// 不得放入全局缓存、持久化存储或日志。
type Vault struct {
	mu            sync.RWMutex
	byOriginal    map[string]string
	byPlaceholder map[string]string
	reserved      map[string]struct{}
	missing       map[string]struct{}
	state         *placeholderKeyState
	ctx           context.Context
	restoreMiss   func(context.Context, string) error
	bytes         int
	err           error
	maskReplacer  *maskMatcher
	scope         string
	pendingGrants []string
	scopeSnapshot *scopeMappingSnapshot
}

// ReserveText 登记同一请求中尚未处理的原始文本，用于避免占位符与请求
// 自带文本发生冲突。
func (v *Vault) ReserveText(text string) {
	if v == nil || !strings.Contains(text, "MASKED_") {
		return
	}
	v.reserveCandidates(text)
}

var maskedPrefixBytes = []byte("MASKED_")

func (v *Vault) ReserveBytes(body []byte) {
	if v != nil && bytes.Contains(body, maskedPrefixBytes) {
		v.reserveCandidatesBytes(body)
	}
}

func (v *Vault) reserveCandidatesBytes(body []byte) {
	reservePlaceholders(v, reservedPlaceholderPattern.FindAll(body, -1), func(b []byte) string { return string(b) })
}

func (v *Vault) reserveCandidates(text string) {
	reservePlaceholders(v, reservedPlaceholderPattern.FindAllString(text, -1), strings.Clone)
}

// 只在首次登记时复制，避免保留请求正文或为重复占位符分配内存。
func reservePlaceholders[T string | []byte](v *Vault, placeholders []T, clone func(T) string) {
	if len(placeholders) == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, placeholder := range placeholders {
		if len(placeholder) > maxPlaceholderBytes {
			v.err = fmt.Errorf("请求中的占位符超过 %d 字节上限", maxPlaceholderBytes)
			return
		}
		if _, exists := v.reserved[string(placeholder)]; exists {
			continue
		}
		if v.reserved == nil {
			v.reserved = make(map[string]struct{}, len(placeholders))
		}
		v.reserved[clone(placeholder)] = struct{}{}
	}
}

func NewVault() *Vault {
	return NewVaultWithContext(context.Background())
}

func NewVaultWithContext(ctx context.Context) *Vault {
	return newVault(ctx, &memoryPlaceholderState, nil)
}

// NewVault 创建绑定当前映射库的请求级 Vault；审计回调由请求所属管线提供。
func (s *MappingStore) NewVault(ctx context.Context, restoreMiss func(context.Context, string) error) *Vault {
	return newVault(ctx, &s.placeholderState, restoreMiss)
}

// NewScopedVault 仅加载该调用方会话已授权的映射。空范围退为请求内恢复。
func (s *MappingStore) NewScopedVault(ctx context.Context, scope string, restoreMiss func(context.Context, string) error) *Vault {
	v := s.NewVault(ctx, restoreMiss)
	if scope != "" {
		v.err = s.loadScope(ctx, scope, v)
		v.scope = scope
	}
	return v
}

func newVault(ctx context.Context, state *placeholderKeyState, restoreMiss func(context.Context, string) error) *Vault {
	return &Vault{
		byOriginal:    make(map[string]string),
		byPlaceholder: make(map[string]string),
		state:         state,
		ctx:           ctx,
		restoreMiss:   restoreMiss,
	}
}

// Err 返回请求级映射的错误，响应出口必须在写出前检查。
func (v *Vault) Err() error {
	if v == nil {
		return nil
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.err
}

func (v *Vault) Empty() bool {
	if v == nil {
		return true
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.byPlaceholder) == 0
}

func (v *Vault) CanRestore() bool {
	return v != nil && (!v.Empty() || v.state.store != nil || v.Err() != nil)
}

// Generation 随本次请求新增映射递增，用于使已处理正文缓存失效。
func (v *Vault) Generation() int {
	if v == nil {
		return 0
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.byPlaceholder)
}

// Clear 释放当前请求持有的全部明文、占位符和冲突检查文本。
func (v *Vault) Clear() {
	if v == nil {
		return
	}
	v.mu.Lock()
	if v.scopeSnapshot == nil {
		clear(v.byOriginal)
		clear(v.byPlaceholder)
	} else {
		v.byOriginal = make(map[string]string)
		v.byPlaceholder = make(map[string]string)
	}
	clear(v.reserved)
	clear(v.missing)
	v.pendingGrants = nil
	v.maskReplacer = nil
	v.scopeSnapshot = nil
	v.bytes = 0
	v.err = nil
	v.mu.Unlock()
}

// Mask 使用语义类型和进程级密钥保护的稳定标识替换命中区间。同一原文在
// 进程内的不同请求复用同一占位符，提升上游前缀缓存命中。明文只用于请求
// 与有界会话缓存；占位符不包含可直接推断明文的哈希、长度或尾号。
func (v *Vault) Mask(text string, matches []RedactionMatch) (string, error) {
	if v == nil {
		return "", fmt.Errorf("敏感信息映射仓未初始化")
	}
	if err := v.Err(); err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return text, nil
	}
	matches = sortedRedactionMatches(matches)

	// 先校验完整区间，再批量加载本段需要的历史映射；非法输入不能触发持久写入。
	last := 0
	for _, match := range matches {
		if err := v.ctx.Err(); err != nil {
			return "", err
		}
		if match.Start < last || match.Start < 0 || match.End > len(text) || match.Start >= match.End {
			return "", fmt.Errorf("敏感信息规则 %q 返回了无效或重叠区间", match.Rule)
		}
		if text[match.Start:match.End] != match.Original {
			return "", fmt.Errorf("敏感信息规则 %q 返回的原文与命中区间不一致", match.Rule)
		}
		last = match.End
	}
	if err := v.prepareMappings(matches, text); err != nil {
		return "", err
	}
	return v.maskSorted(text, matches)
}

// maskSorted applies ranges already ordered, validated, and preloaded by its caller.
func (v *Vault) maskSorted(text string, matches []RedactionMatch) (string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	var builder strings.Builder
	builder.Grow(len(text))
	last := 0
	for _, match := range matches {
		if err := v.ctx.Err(); err != nil {
			return "", err
		}
		placeholder, ok := v.byOriginal[match.Original]
		if !ok {
			return "", fmt.Errorf("脱敏区间缺少原文映射")
		}
		builder.WriteString(text[last:match.Start])
		builder.WriteString(placeholder)
		last = match.End
	}
	builder.WriteString(text[last:])
	return builder.String(), nil
}

// prepareMappings 为一批已校验的区间复用或创建映射。批内按原文去重。
func (v *Vault) prepareMappings(matches []RedactionMatch, source string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	var originals []string
	var seen map[string]string
	for _, match := range matches {
		if _, known := v.byOriginal[match.Original]; known {
			continue
		}
		if seen == nil {
			seen = make(map[string]string)
		}
		if _, duplicate := seen[match.Original]; duplicate {
			continue
		}
		seen[match.Original] = match.Type
		originals = append(originals, match.Original)
	}
	if len(originals) == 0 {
		return nil
	}
	store := v.state.store
	var stored map[string]string
	var err error
	if store != nil {
		stored, err = store.lookupOriginals(v.ctx, originals)
	}
	if err != nil {
		return fmt.Errorf("读取持久脱敏映射失败: %w", err)
	}
	var writes []mappingWrite
	var pending map[string]struct{}
	if !strings.Contains(source, "MASKED_") {
		source = ""
	}
	for _, original := range originals {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		if placeholder, found := stored[original]; found {
			if err := v.addMappingLocked(original, placeholder); err != nil {
				return err
			}
			continue
		}
		kind := normalizePlaceholderType(seen[original])
		placeholder, err := v.newPlaceholderLocked(kind, original, source, pending)
		if err != nil {
			return err
		}
		if store == nil {
			if err := v.addMappingLocked(original, placeholder); err != nil {
				return err
			}
			continue
		}
		if pending == nil {
			pending = make(map[string]struct{})
		}
		pending[placeholder] = struct{}{}
		writes = append(writes, mappingWrite{original, kind, placeholder})
	}
	if len(writes) == 0 {
		return nil
	}
	if err := store.putMappings(v.ctx, writes); err != nil {
		return err
	}
	for _, item := range writes {
		if err := v.addMappingLocked(item.original, item.placeholder); err != nil {
			return err
		}
	}
	return nil
}

func (v *Vault) newPlaceholderLocked(kind, original, source string, pending map[string]struct{}) (string, error) {
	key, err := v.state.getKey()
	if err != nil {
		return "", err
	}
	for counter := byte(0); counter < 16; counter++ {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte{counter})
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(original))
		token := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac.Sum(nil)[:8])
		placeholder := "MASKED_" + kind + "_" + token + "_END"
		if strings.Contains(source, placeholder) {
			continue
		}
		if _, exists := v.reserved[placeholder]; exists {
			continue
		}
		if _, exists := v.byPlaceholder[placeholder]; exists {
			continue
		}
		if _, exists := pending[placeholder]; exists {
			continue
		}
		return placeholder, nil
	}
	return "", fmt.Errorf("生成无冲突的敏感信息占位符失败")
}

func (s *placeholderKeyState) getKey() ([]byte, error) {
	s.once.Do(func() {
		if s.store != nil {
			s.key, s.err = s.store.PlaceholderKey()
			return
		}
		s.key = make([]byte, 32)
		if _, err := rand.Read(s.key); err != nil {
			s.err = fmt.Errorf("生成敏感信息占位符密钥失败: %w", err)
			s.key = nil
		}
	})
	return s.key, s.err
}

func (v *Vault) addMappingLocked(original, placeholder string) error {
	if existing, ok := v.byPlaceholder[placeholder]; ok {
		if existing != original {
			v.err = fmt.Errorf("敏感信息占位符映射冲突")
			return v.err
		}
		return nil
	}
	original, placeholder = strings.Clone(original), strings.Clone(placeholder)
	if v.scopeSnapshot != nil {
		v.byOriginal = maps.Clone(v.byOriginal)
		v.byPlaceholder = maps.Clone(v.byPlaceholder)
		v.scopeSnapshot = nil
	}
	if v.scope != "" {
		v.pendingGrants = append(v.pendingGrants, placeholder)
	}
	v.byOriginal[original] = placeholder
	v.byPlaceholder[placeholder] = original
	v.bytes += len(original) + len(placeholder)
	v.maskReplacer = nil
	return nil
}

func normalizePlaceholderType(kind string) string {
	kind = strings.ToUpper(strings.TrimSpace(kind))
	var builder strings.Builder
	for _, current := range kind {
		if current >= 'A' && current <= 'Z' || current >= '0' && current <= '9' || current == '_' {
			builder.WriteRune(current)
		}
	}
	kind = strings.Trim(builder.String(), "_")
	if len(kind) > 64 {
		kind = kind[:64]
	}
	if kind == "" {
		return "SENSITIVE"
	}
	return kind
}

// Restore 还原当前请求中的完整语义占位符。占位符必须位于独立的标识符边界，
// 未知值和部分匹配均保持原样；仅使用本次识别及会话授权映射，miss 记审计回调。
func (v *Vault) Restore(text string) string {
	if v == nil || text == "" {
		return text
	}
	restorer := NewStreamRestorer(v)
	return restorer.Feed(text) + restorer.Flush()
}

func (v *Vault) lookupPlaceholder(placeholder string) (string, bool) {
	v.mu.Lock()
	if original, known := v.byPlaceholder[placeholder]; known {
		v.mu.Unlock()
		return original, true
	}
	if _, missed := v.missing[placeholder]; missed || v.err != nil {
		v.mu.Unlock()
		return "", false
	}
	// 不能凭模型返回的占位符解密全库；只有本次识别或已加载的会话映射可恢复。
	if v.missing == nil {
		v.missing = make(map[string]struct{})
	}
	v.missing[strings.Clone(placeholder)] = struct{}{}
	v.mu.Unlock()
	if v.restoreMiss != nil {
		if err := v.restoreMiss(v.ctx, placeholder); err != nil {
			v.mu.Lock()
			v.err = fmt.Errorf("记录脱敏还原未命中失败: %w", err)
			v.mu.Unlock()
		}
	}
	return "", false
}

// MaskKnown 将文本中已经登记到当前请求 Vault 的敏感原文替换为对应占位符。
// 它用于对协议解析阶段提前提取的观测文本应用与请求体一致的脱敏映射。
func (v *Vault) MaskKnown(text string) string {
	if v == nil || text == "" {
		return text
	}
	v.mu.Lock()
	if len(v.byOriginal) == 0 {
		v.mu.Unlock()
		return text
	}
	if v.maskReplacer == nil {
		if v.scopeSnapshot != nil {
			v.maskReplacer = v.scopeSnapshot.maskReplacer()
		} else {
			v.maskReplacer = newMaskMatcher(v.byOriginal)
		}
	}
	matcher := v.maskReplacer
	v.mu.Unlock()
	masked, err := maskKnownText(matcher, text)
	if _, embedded := err.(*embeddedOriginalError); embedded {
		masked, err = v.maskKnownIdentifiers(matcher, text)
	}
	if err != nil {
		v.mu.Lock()
		if v.err == nil {
			v.err = err
		}
		v.mu.Unlock()
		return text
	}
	return masked
}

// AddedPlaceholders 按出现顺序返回 after 相对 before 新增的占位符列表（去重）。
func AddedPlaceholders(before, after string) []string {
	existing := make(map[string]struct{})
	for _, token := range reservedPlaceholderPattern.FindAllString(before, -1) {
		existing[token] = struct{}{}
	}
	seen := make(map[string]struct{})
	var tokens []string
	for _, token := range reservedPlaceholderPattern.FindAllString(after, -1) {
		if _, ok := existing[token]; ok {
			continue
		}
		if _, ok := seen[token]; !ok {
			seen[token] = struct{}{}
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// AddedPlaceholderTypes 按出现顺序返回 after 相对 before 新增占位符的类型（去重），
// 审计据此说明命中了哪类已知值，不暴露原文。
func AddedPlaceholderTypes(before, after string) []string {
	seen := make(map[string]struct{})
	var types []string
	for _, token := range AddedPlaceholders(before, after) {
		body := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(token, "MASKED_"), "_END"), "_PRESERVE_EXACTLY")
		kind := body[:len(body)-len("_")-13]
		if _, ok := seen[kind]; !ok {
			seen[kind] = struct{}{}
			types = append(types, kind)
		}
	}
	return types
}

// maskKnownText 跳过已有占位符，占位符本身不可再掩码，否则短原值会破坏类型名或标识。
// 占位符两侧由 \b 保证是非标识符字符，分段后各段边界仍是真实的标识符边界。
func maskKnownText(matcher *maskMatcher, text string) (string, error) {
	if !strings.Contains(text, "MASKED_") {
		return matcher.replace(text)
	}
	spans := reservedPlaceholderPattern.FindAllStringIndex(text, -1)
	if len(spans) == 0 {
		return matcher.replace(text)
	}
	var out strings.Builder
	last := 0
	for _, span := range spans {
		piece, err := matcher.replace(text[last:span[0]])
		if err != nil {
			return text, err
		}
		out.WriteString(piece)
		out.WriteString(text[span[0]:span[1]])
		last = span[1]
	}
	piece, err := matcher.replace(text[last:])
	if err != nil {
		return text, err
	}
	out.WriteString(piece)
	return out.String(), nil
}

// KnownSnapshotID 返回当前 Vault 只读共享的会话映射快照 ID。
// 一旦本轮新增了映射发生写时复制，或未使用会话快照，均返回 0，
// 用于控制外层 knownCleanMemo 仅在已知集合完全不变时跳过重扫。
func (v *Vault) KnownSnapshotID() uint64 {
	if v == nil {
		return 0
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.scopeSnapshot == nil {
		return 0
	}
	return v.scopeSnapshot.id
}

// AuditPlaceholder 只返回请求内已建立的持久映射引用，不创建映射或授予恢复权限。
func (v *Vault) AuditPlaceholder(original string) string {
	if v == nil || v.state.store == nil {
		return ""
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.byOriginal[original]
}
