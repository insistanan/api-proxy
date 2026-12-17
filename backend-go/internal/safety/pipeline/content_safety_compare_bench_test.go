package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// 检测缓存独立对照。每个片段使用新摘要，命中时仍需从本轮正文取回原值。
func BenchmarkCredentialMemo(b *testing.B) {
	for _, tc := range []struct{ name, text string }{
		{"short", `{"password":"exampleValue75"}`},
		{"history", strings.Repeat("ordinary local variable and documentation ", 64) + "password=exampleValue75"},
		{"fresh", strings.Repeat("ordinary local variable and documentation ", 64)},
	} {
		for _, cached := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/cache=%t", tc.name, cached), func(b *testing.B) {
				snapshot := benchSnapshot(b)
				direct := func(text string) []sensitive.RedactionMatch { return snapshot.credential.FindField("", text) }
				scan := direct
				if cached {
					scan = func(text string) []sensitive.RedactionMatch {
						return snapshot.credentialMatches("", text, &segmentDigest{})
					}
				}
				want := direct(tc.text)
				for range 2 {
					if !slices.Equal(scan(strings.Clone(tc.text)), want) {
						b.Fatal("缓存命中与直接检测的规则或位置不一致")
					}
				}
				b.SetBytes(int64(len(tc.text)))
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					text := tc.text
					if tc.name == "fresh" {
						text += strconv.Itoa(i)
						i++
					}
					if len(scan(text)) != len(want) {
						b.Fatal("检测结果数量变化")
					}
				}
				b.ReportMetric(float64(len(snapshot.memo.current)), "current-entries")
				b.ReportMetric(float64(len(snapshot.memo.previous)), "previous-entries")
			})
		}
	}
}

// 每轮切换真实策略修订，核对旧检测摘要不会跨修订复用。两组都经过快照查询。
func BenchmarkCredentialMemoRevision(b *testing.B) {
	text := strings.Repeat("ordinary local variable and documentation ", 64) + "password=sampleValue82"
	for _, change := range []bool{false, true} {
		b.Run(fmt.Sprintf("switch=%t", change), func(b *testing.B) {
			hook := &contentSafetyPreRequestHook{cfgManager: &config.ConfigManager{}}
			settings := [2]config.ContentSafetyConfig{benchSafetySettings(), benchSafetySettings()}
			settings[0].Credential.EnabledRules = []string{config.CredentialRuleNamedSecret}
			settings[1].Credential.EnabledRules = []string{config.CredentialRulePrivateKey}
			scan := func(rev uint64) {
				i := (rev - 1) % 2
				snapshot, err := hook.currentSnapshot(&settings[i], rev)
				if err != nil {
					b.Fatal(err)
				}
				matches := snapshot.credentialMatches("", text, &segmentDigest{})
				if snapshot.revision != rev || len(matches) != 1-int(i) || i == 0 && matches[0].Original != "sampleValue82" {
					b.Fatal("切换策略后使用了错误的检测结果")
				}
			}
			rev := uint64(1)
			scan(rev)
			b.ReportAllocs()
			for b.Loop() {
				if change {
					rev++
				}
				scan(rev)
			}
		})
	}
}

func openHistoryStore(b *testing.B) *sensitive.MappingStore {
	b.Helper()
	dir := b.TempDir()
	store, err := sensitive.NewMappingStore(filepath.Join(dir, "mapping.db"), filepath.Join(dir, "master-key"))
	if err != nil {
		b.Fatal(err)
	}
	return store
}

func benchMappingStore(b *testing.B) *sensitive.MappingStore {
	b.Helper()
	store := openHistoryStore(b)
	b.Cleanup(func() {
		if err := store.Close(); err != nil {
			b.Error(err)
		}
	})
	return store
}

func runHistoryHook(ctx context.Context, hook *contentSafetyPreRequestHook, meta HookContext, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://upstream.invalid/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	out, err := hook.Run(ctx, meta, HookResult{RequestBody: body, UpstreamRequest: req})
	return out.RequestBody, err
}

func seedHistoryScope(b *testing.B, store *sensitive.MappingStore, scope, value string) string {
	b.Helper()
	seed := store.NewScopedVault(b.Context(), scope, nil)
	defer seed.Clear()
	ref, err := seed.Mask(value, []sensitive.RedactionMatch{{Type: "CUSTOM", Original: value, End: len(value)}})
	if err != nil {
		b.Fatal(err)
	}
	if err := seed.CommitScope(); err != nil {
		b.Fatal(err)
	}
	return ref
}

// 所有会话扫描同一份正文，带命中的对照中每个会话只授权其中一个值。
func prepareHistoryBenchmark(b *testing.B, scopes int, withHit bool) (*contentSafetySnapshot, func(int) error) {
	b.Helper()
	values := make([]string, 8)
	for i := range values {
		values[i] = fmt.Sprintf("historyValue%02d", i)
	}
	messages := make([]map[string]string, 32)
	for i := range messages {
		messages[i] = map[string]string{"role": "user", "content": strconv.Itoa(i) + strings.Repeat(" inspect ordinary project files ", 128)}
	}
	clean := len(messages)
	if withHit {
		clean--
		messages[clean]["content"] = strings.Join(values, " ")
	}
	body, err := json.Marshal(map[string]any{"messages": messages})
	if err != nil {
		b.Fatal(err)
	}
	store := benchMappingStore(b)
	ctx := b.Context()
	hook := &contentSafetyPreRequestHook{cfgManager: &config.ConfigManager{}}
	snapshot := benchSnapshot(b)
	names := make([]string, scopes)
	ids := make([]uint64, scopes)
	want := make([][]byte, scopes)
	run := func(i int) error {
		vault := store.NewScopedVault(ctx, names[i], nil)
		defer vault.Clear()
		if err := vault.Err(); err != nil {
			return err
		}
		if vault.KnownSnapshotID() != ids[i] || ids[i] == 0 || vault.Generation() != 1 {
			return fmt.Errorf("会话 %d 未复用单值授权快照", i)
		}
		meta := HookContext{APIType: "messages", RedactionScope: names[i], preRequestSnapshot: snapshot, redactionVault: vault}
		out, err := runHistoryHook(ctx, hook, meta, body)
		if err != nil {
			return err
		}
		if !bytes.Equal(want[i], out) || vault.KnownSnapshotID() != ids[i] {
			return fmt.Errorf("会话 %d 的脱敏范围或授权发生变化", i)
		}
		return nil
	}
	for i := range scopes {
		names[i] = fmt.Sprintf("history-%d", i)
		ref := seedHistoryScope(b, store, names[i], values[i])
		want[i] = bytes.Replace(body, []byte(values[i]), []byte(ref), 1)
		warm := store.NewScopedVault(ctx, names[i], nil)
		if err := warm.Err(); err != nil {
			b.Fatal(err)
		}
		ids[i] = warm.KnownSnapshotID()
		warm.Clear()
		if err := run(i); err != nil {
			b.Fatal(err)
		}
	}
	if len(snapshot.knownClean.current) != scopes*clean {
		b.Fatal("洁净摘要应按会话隔离且不包含命中片段")
	}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	return snapshot, run
}

func BenchmarkPreRequestConcurrentScopes(b *testing.B) {
	for _, scopes := range []int{1, 8} {
		b.Run(fmt.Sprintf("scopes=%d", scopes), func(b *testing.B) {
			_, run := prepareHistoryBenchmark(b, scopes, true)
			benchConcurrentSafety(b, func(worker, iteration int) error {
				return run((worker + iteration) % scopes)
			})
		})
	}
}

// 每轮重新加载授权并经过完整 Hook。cold 只清空洁净摘要，保留检测缓存和数据库快照。
func BenchmarkPreRequestPersistentHistory(b *testing.B) {
	for _, scopes := range []int{1, 8} {
		for _, reuse := range []bool{false, true} {
			b.Run(fmt.Sprintf("scopes=%d/reuseClean=%t", scopes, reuse), func(b *testing.B) {
				snapshot, run := prepareHistoryBenchmark(b, scopes, false)
				// 计时外将预热摘要放到旧代。每段正文各不相同，晋升数即本轮复用数。
				memo := &snapshot.knownClean
				warm := memo.current
				memo.current, memo.previous = make(map[[32]byte]struct{}), warm
				if !reuse {
					memo.previous = nil
				}
				if err := run(0); err != nil {
					b.Fatal(err)
				}
				skipped := 0
				for key := range memo.current {
					if _, ok := memo.previous[key]; ok {
						skipped++
					}
				}
				if reuse && skipped != len(warm)/scopes || !reuse && skipped != 0 {
					b.Fatalf("单轮洁净摘要晋升数量不符 %d", skipped)
				}
				memo.current, memo.previous = warm, nil
				i := 0
				for b.Loop() {
					if !reuse {
						snapshot.knownClean = knownCleanMemo{}
					}
					if err := run(i % scopes); err != nil {
						b.Fatal(err)
					}
					i++
				}
				b.ReportMetric(float64(skipped), "clean-promotions/probe")
			})
		}
	}
}

// 每批从同一份普通历史开始。分开测量已授权、已有密文但尚未授权和首次写入。
func BenchmarkPreRequestGrantChanges(b *testing.B) {
	const rounds = 64
	const scope = "grant-history"
	prefix := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("inspect the ordinary project files ", 2048) + `"},{"role":"user","content":"`)
	const suffix = `"}]}`
	values := make([]string, rounds)
	bodies := make([][]byte, rounds)
	for i := range values {
		values[i] = fmt.Sprintf("reader%02d@example.org", i)
		bodies[i] = []byte(string(prefix) + values[i] + suffix)
	}
	for _, mode := range []string{"authorized", "stored", "new"} {
		b.Run(mode, func(b *testing.B) {
			ctx := b.Context()
			hook := &contentSafetyPreRequestHook{cfgManager: &config.ConfigManager{}}
			snapshot := benchSnapshot(b)
			var store *sensitive.MappingStore
			var previous uint64
			refs := make([]string, rounds)
			start := func() {
				snapshot.knownClean = knownCleanMemo{}
				store = openHistoryStore(b)
				seedHistoryScope(b, store, scope, "unrelatedValue15")
				if mode != "new" {
					seedScope := ""
					if mode == "authorized" {
						seedScope = scope
					}
					seed := store.NewScopedVault(ctx, seedScope, nil)
					defer seed.Clear()
					for _, value := range values {
						if _, err := seed.Mask(value, []sensitive.RedactionMatch{{Type: "EMAIL", Original: value, End: len(value)}}); err != nil {
							b.Fatal(err)
						}
					}
					if err := seed.CommitScope(); err != nil {
						b.Fatal(err)
					}
				}
				warm := store.NewScopedVault(ctx, scope, nil)
				defer warm.Clear()
				meta := HookContext{APIType: "messages", RedactionScope: scope, preRequestSnapshot: snapshot, redactionVault: warm}
				body := []byte(string(prefix) + "ordinary" + suffix)
				out, err := runHistoryHook(ctx, hook, meta, body)
				if err != nil || !bytes.Equal(body, out) || warm.KnownSnapshotID() == 0 {
					b.Fatalf("历史预热失败 %v", err)
				}
				previous = warm.KnownSnapshotID()
			}
			load := func(i int) *sensitive.Vault {
				v := store.NewScopedVault(ctx, scope, nil)
				if err := v.Err(); err != nil {
					b.Fatal(err)
				}
				id := v.KnownSnapshotID()
				want := 1 + i
				if mode == "authorized" {
					want = 1 + rounds
				}
				if id == 0 || (id == previous) != (i == 0 || mode == "authorized") || v.Generation() != want {
					b.Fatalf("第 %d 轮授权快照或映射数不符", i)
				}
				if i > 0 && v.AuditPlaceholder(values[i-1]) != refs[i-1] {
					b.Fatal("上轮新增的授权未持久化")
				}
				previous = id
				return v
			}
			checkBatch := func(i int) {
				current := load(i)
				defer current.Clear()
				other := store.NewScopedVault(ctx, "independent", nil)
				defer other.Clear()
				joined := strings.Join(refs[:i], " ")
				if current.Restore(joined) != strings.Join(values[:i], " ") || other.Restore(joined) != joined {
					b.Fatal("本会话还原或跨会话隔离不符")
				}
				if err := errors.Join(current.Err(), other.Err()); err != nil {
					b.Fatal(err)
				}
				wantRows := 1 + rounds
				if mode == "new" {
					wantRows = 1 + i
				}
				rows, err := store.RowCount()
				if err != nil || rows != wantRows {
					b.Fatalf("映射条数 %d，预期 %d，读取错误 %v", rows, wantRows, err)
				}
			}
			defer func() {
				if err := store.Close(); err != nil {
					b.Error(err)
				}
			}()
			start()
			b.SetBytes(int64(len(bodies[0])))
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if i == rounds {
					b.StopTimer()
					checkBatch(i)
					if err := store.Close(); err != nil {
						b.Fatal(err)
					}
					start()
					i = 0
					b.StartTimer()
				}
				v := load(i)
				meta := HookContext{APIType: "messages", RedactionScope: scope, preRequestSnapshot: snapshot, redactionVault: v}
				out, err := runHistoryHook(ctx, hook, meta, bodies[i])
				if err != nil {
					b.Fatal(err)
				}
				refs[i] = v.AuditPlaceholder(values[i])
				if (v.KnownSnapshotID() == 0) != (mode != "authorized") || refs[i] == "" ||
					!bytes.HasPrefix(out, prefix) || string(out[len(prefix):]) != refs[i]+suffix {
					b.Fatal("脱敏输出或写时复制状态不符")
				}
				v.Clear()
				i++
			}
			checkBatch(i)
		})
	}
}

// 仅测一次事件的引用收集。预先建立可逆映射，独立审计每轮仍会更新 last_access。
func BenchmarkAuditRefs(b *testing.B) {
	for _, count := range []int{0, 1, 16, 17} {
		for _, action := range []string{sensitive.BlockedLogActionMasked, sensitive.BlockedLogActionBlocked} {
			b.Run(fmt.Sprintf("%s/distinct=%d", action, count), func(b *testing.B) {
				store := benchMappingStore(b)
				ctx := b.Context()
				vault := store.NewVault(ctx, nil)
				defer vault.Clear()
				metadata := HookContext{auditStore: store, redactionVault: vault}
				var matches []sensitive.RedactionMatch
				var text strings.Builder
				for i := range count {
					value := fmt.Sprintf("person%02d@example.org", i)
					for range 2 {
						start := text.Len()
						text.WriteString(value)
						matches = append(matches, sensitive.RedactionMatch{Original: value, Type: "EMAIL", Start: start, End: text.Len()})
						text.WriteByte(' ')
					}
				}
				if action == sensitive.BlockedLogActionMasked {
					if _, err := vault.Mask(text.String(), matches); err != nil {
						b.Fatal(err)
					}
				}
				want, truncated, err := collectAuditRefs(ctx, metadata, action, matches)
				if err != nil {
					b.Fatal(err)
				}
				refs := strings.Fields(want)
				if len(refs) != min(count, sensitive.MaxAuditRefsPerEvent) || truncated != (count > sensitive.MaxAuditRefsPerEvent) {
					b.Fatal("引用数量或截断标记异常")
				}
				for i, ref := range refs {
					lookup, err := store.LookupRevealRefContext(ctx, ref)
					if err != nil || !lookup.Found || lookup.Original != matches[2*i].Original {
						b.Fatalf("第 %d 个引用无法按原顺序读取 %v", i+1, err)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					got, cut, err := collectAuditRefs(ctx, metadata, action, matches)
					if err != nil || got != want || cut != truncated {
						b.Fatalf("重复采集引用不一致 %v", err)
					}
				}
				b.ReportMetric(float64(len(refs)), "refs/op")
			})
		}
	}
}

func BenchmarkAllowlistMiss(b *testing.B) {
	for _, count := range []int{0, 4, config.MaxAllowlistTotalItems} {
		for _, length := range []int{32, 512} {
			for _, prefix := range []int{4, 24} {
				b.Run(fmt.Sprintf("patterns=%d/bytes=%d/prefix=%d", count, length, prefix), func(b *testing.B) {
					var index allowlistIndex
					if count == 0 {
						index.entries = map[string]struct{}{"literal": {}}
					}
					for i := range count {
						index.patterns = append(index.patterns, "*"+strings.Repeat("a", prefix)+strconv.Itoa(i))
					}
					value := strings.Repeat("a", length)
					b.ReportAllocs()
					for b.Loop() {
						if index.allows(value) {
							b.Fatal("通配末尾失配时不应放行")
						}
					}
				})
			}
		}
	}
}

// 从已经完成片段写回的同一份对象开始，只比较序列化阶段。
func BenchmarkSafetyJSONEncoding(b *testing.B) {
	for _, tc := range []struct {
		name     string
		step     int
		fallback bool
	}{{"unchanged", 0, false}, {"tail", 64, false}, {"scattered", 4, false}, {"fallback", 64, true}} {
		messages := make([]map[string]string, 64)
		segments := make([]SafetySegment, len(messages))
		for i := range messages {
			value := strings.Repeat("ordinary conversation ", 128)
			messages[i] = map[string]string{"content": value, "role": "user"}
			segments[i] = SafetySegment{Path: fmt.Sprintf("messages[%d].content", i), Mutable: true, Original: value, Text: value}
		}
		payload := map[string]any{"messages": messages}
		raw, err := codec.MarshalJSONNoEscape(payload)
		if err != nil {
			b.Fatal(err)
		}
		// 非规范空白让原样透传、补丁与完整序列化可以从字节上区分。
		raw = bytes.Replace(raw, []byte(`{"messages":`), []byte("{\n  \"messages\":"), 1)
		for i := range segments {
			if tc.step > 0 && (i+1)%tc.step == 0 {
				segments[i].Changed = true
				segments[i].NonPatchable = tc.fallback
				segments[i].Text = "updated"
				messages[i]["content"] = segments[i].Text
			}
		}
		encoded, err := codec.MarshalJSONNoEscape(payload)
		if err != nil {
			b.Fatal(err)
		}
		for _, patch := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/patch=%t", tc.name, patch), func(b *testing.B) {
				want := encoded
				if patch && !tc.fallback {
					want = bytes.Replace(encoded, []byte(`{"messages":`), []byte("{\n  \"messages\":"), 1)
				}
				b.SetBytes(int64(len(raw)))
				b.ReportAllocs()
				var out []byte
				var patched, reencoded int
				for b.Loop() {
					if patch {
						if tc.step == 0 {
							out = raw
							continue
						}
						var ok bool
						out, ok = patchChangedSegments(raw, segments)
						if ok {
							patched++
							continue
						}
					}
					out, err = codec.MarshalJSONNoEscape(payload)
					if err != nil {
						b.Fatal(err)
					}
					reencoded++
				}
				if !bytes.Equal(out, want) {
					b.Fatal("序列化结果或未改动区间与预期不符")
				}
				prefix := 0
				for prefix < min(len(raw), len(out)) && raw[prefix] == out[prefix] {
					prefix++
				}
				b.ReportMetric(float64(prefix), "encoding-prefix-B")
				b.ReportMetric(float64(patched)/float64(b.N), "patched/op")
				b.ReportMetric(float64(reencoded)/float64(b.N), "reencoded/op")
			})
		}
	}
}
