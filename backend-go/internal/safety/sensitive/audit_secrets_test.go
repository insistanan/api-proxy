package sensitive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAuditSecretRefs_EncryptedAndIsolatedFromRestoration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mappings.db")
	store, err := NewMappingStore(dbPath, filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	secret := "sk-live-audit-isolated-99887766"
	ref, err := store.PutAuditSecret(context.Background(), secret, "API_KEY")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(ref, "AUDIT_API_KEY_"), "引用应带 AUDIT_ 前缀: %q", ref)
	require.True(t, strings.HasSuffix(ref, "_END"))

	// 同一原文幂等复用同一审计引用。
	refAgain, err := store.PutAuditSecret(context.Background(), secret, "API_KEY")
	require.NoError(t, err)
	require.Equal(t, ref, refAgain)

	// WAL 中的写入未必已出现在数据库主文件，还需查询当前可见的持久字段。
	var mac, ciphertext []byte
	require.NoError(t, store.db.QueryRowContext(t.Context(), `SELECT original_hmac, original_ct FROM audit_secret_refs WHERE ref = ?`, ref).Scan(&mac, &ciphertext))
	require.NotEmpty(t, mac)
	require.NotEmpty(t, ciphertext)
	require.NotContains(t, string(mac), secret)
	require.NotContains(t, string(ciphertext), secret)
	raw, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.NotContains(t, string(raw), secret)

	// LookupRevealRef 可以按需解密，LookupPlaceholder（还原路径）无法命中。
	revealed, err := store.LookupRevealRef(ref)
	require.NoError(t, err)
	require.True(t, revealed.Found)
	require.Equal(t, secret, revealed.Original)

	restoreLookup, err := store.LookupPlaceholder(ref)
	require.NoError(t, err)
	require.False(t, restoreLookup.Found)

	// 审计表原文绝不进入任何会话 Vault 的还原或已知掩码集合。
	vault := store.NewScopedVault(context.Background(), "session-a", nil)
	require.Equal(t, ref, vault.Restore(ref))
	require.Equal(t, "value="+secret, vault.MaskKnown("value="+secret))

	// Purge 清理过期审计引用。
	expired := time.Now().UTC().Add(-(mappingTTL + time.Hour)).Format(mappingTimeLayout)
	_, err = store.db.Exec(`UPDATE audit_secret_refs SET last_access = ? WHERE ref = ?`, expired, ref)
	require.NoError(t, err)
	beforePurge, err := store.LookupRevealRefContext(t.Context(), ref)
	require.NoError(t, err)
	require.Empty(t, beforePurge)
	var accessed string
	require.NoError(t, store.db.QueryRowContext(t.Context(), `SELECT last_access FROM audit_secret_refs WHERE ref = ?`, ref).Scan(&accessed))
	require.Equal(t, expired, accessed)
	require.NoError(t, store.Purge())
	var remaining int
	require.NoError(t, store.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_secret_refs WHERE ref = ?`, ref).Scan(&remaining))
	require.Zero(t, remaining)

	afterPurge, err := store.LookupRevealRef(ref)
	require.NoError(t, err)
	require.False(t, afterPurge.Found)

	// 取消信号必须立即传播，不再发起查询。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = store.LookupRevealRefContext(canceledCtx, ref)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.LookupRevealRefContext(canceledCtx, "MASKED_PHONE_ABCDEFGHIJKLM_PRESERVE_EXACTLY")
	require.ErrorIs(t, err, context.Canceled)
}

func TestLookupRevealRefContext_CancelWhileWaitingForConnection(t *testing.T) {
	dir := t.TempDir()
	store, err := NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	// 两种查询都会更新最后访问时间，共用唯一写连接。
	conn, err := store.db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	for _, ref := range []string{"AUDIT_EMAIL_ABCDEFGHIJKLM_END", "MASKED_EMAIL_ABCDEFGHIJKLM_END"} {
		t.Run(ref, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			before := store.db.Stats().WaitCount
			result := make(chan error, 1)
			go func() {
				_, err := store.LookupRevealRefContext(ctx, ref)
				result <- err
			}()
			require.Eventually(t, func() bool { return store.db.Stats().WaitCount > before }, time.Second, time.Millisecond)
			cancel()
			select {
			case err := <-result:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(time.Second):
				t.Fatal("请求取消后仍在等待数据库连接")
			}
		})
	}
}

func TestMaskMatcherBloomAndShortOriginals(t *testing.T) {
	// 仅长原值（启用 4-gram Bloom 位图加速）。
	longMatcher := newMaskMatcher(map[string]string{
		"13812345678":      "MASKED_PHONE_AAAAAAAAAAAAA_END",
		"alice@example.io": "MASKED_EMAIL_BBBBBBBBBBBBB_END",
	})
	require.False(t, longMatcher.hasShort)
	require.Equal(t, 11, longMatcher.minLen)

	out, err := longMatcher.replace("no sensitive data in this long coding prompt")
	require.NoError(t, err)
	require.Equal(t, "no sensitive data in this long coding prompt", out)

	out, err = longMatcher.replace("call 13812345678 or mail alice@example.io now")
	require.NoError(t, err)
	require.Equal(t, "call MASKED_PHONE_AAAAAAAAAAAAA_END or mail MASKED_EMAIL_BBBBBBBBBBBBB_END now", out)

	// 含短于 4 字节原值时自动旁路 4-gram Bloom，保持准确替换。
	shortMatcher := newMaskMatcher(map[string]string{
		"ab":          "MASKED_SHORT_CCCCCCCCCCCCC_END",
		"13812345678": "MASKED_PHONE_AAAAAAAAAAAAA_END",
	})
	require.True(t, shortMatcher.hasShort)
	require.Equal(t, 2, shortMatcher.minLen)

	out, err = shortMatcher.replace("x ab y 13812345678")
	require.NoError(t, err)
	require.Equal(t, "x MASKED_SHORT_CCCCCCCCCCCCC_END y MASKED_PHONE_AAAAAAAAAAAAA_END", out)
}
