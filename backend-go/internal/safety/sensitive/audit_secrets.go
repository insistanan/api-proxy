package sensitive

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"
)

const auditSecretRefPrefix = "AUDIT_"

// initAuditSecretSchema 初始化仅供管理台按需解密查看的拦截原文加密表。
// 该表与可还原映射表（redaction_mappings）物理分离，且引用前缀固定为
// AUDIT_，确保阻断命中的原文永远不会进入任何请求的还原作用域。
func (s *MappingStore) initAuditSecretSchema() error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS audit_secret_refs (
			ref TEXT PRIMARY KEY,
			type TEXT NOT NULL DEFAULT '',
			original_hmac BLOB NOT NULL,
			original_ct BLOB NOT NULL,
			created_at TEXT NOT NULL,
			last_access TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_audit_secret_hmac ON audit_secret_refs(original_hmac)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_secret_lru ON audit_secret_refs(last_access)`,
	} {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("初始化拦截原文加密表失败: %w", err)
		}
	}
	return nil
}

// PutAuditSecret 将被阻断的命中原文加密落盘，返回仅用于管理台查看的引用标识。
// 该引用不写入 redaction_mappings，也不授予任何会话还原权限。
func (s *MappingStore) PutAuditSecret(ctx context.Context, original, typeTag string) (string, error) {
	if s == nil || original == "" {
		return "", nil
	}
	if err := s.ensureOpen(); err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	kind := normalizePlaceholderType(typeTag)
	ciphertext, err := s.encrypt([]byte(original))
	if err != nil {
		return "", fmt.Errorf("加密拦截原文失败: %w", err)
	}
	digest := s.hmacAuditOriginal(original)
	ref := s.buildAuditSecretRef(kind, digest)
	now := time.Now().UTC().Format(mappingTimeLayout)

	ioCtx, cancel := context.WithTimeout(ctx, mappingIOTimeout)
	defer cancel()
	var storedRef string
	err = s.db.QueryRowContext(ioCtx, `INSERT INTO audit_secret_refs
		(ref, type, original_hmac, original_ct, created_at, last_access) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(original_hmac) DO UPDATE SET last_access = excluded.last_access RETURNING ref`,
		ref, kind, digest, ciphertext, now, now).Scan(&storedRef)
	if err != nil {
		return "", fmt.Errorf("写入拦截原文加密引用失败: %w", err)
	}
	return storedRef, nil
}

// LookupRevealRef 按引用标识解密管理台查看的原文：
// AUDIT_ 前缀查询拦截原文加密表，其余沿用可逆脱敏映射表。
func (s *MappingStore) LookupRevealRef(ref string) (MappingLookup, error) {
	return s.LookupRevealRefContext(context.Background(), ref)
}

// LookupRevealRefContext 按引用标识解密管理台查看的原文，并尊重调用方取消信号。
func (s *MappingStore) LookupRevealRefContext(ctx context.Context, ref string) (MappingLookup, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MappingLookup{}, err
	}
	ref = strings.TrimSpace(ref)
	if s == nil || ref == "" {
		return MappingLookup{}, nil
	}
	if !strings.HasPrefix(ref, auditSecretRefPrefix) {
		return s.lookupPlaceholder(ctx, ref)
	}
	return s.lookupAuditSecret(ctx, ref)
}

func (s *MappingStore) lookupAuditSecret(ctx context.Context, ref string) (MappingLookup, error) {
	if err := s.ensureOpen(); err != nil {
		return MappingLookup{}, err
	}
	ioCtx, cancel := context.WithTimeout(ctx, mappingIOTimeout)
	defer cancel()
	// 过期与清理之间仍可能查到密文，查看操作不能延长已过期引用的保留期。
	now := time.Now().UTC()
	row := s.db.QueryRowContext(ioCtx, `UPDATE audit_secret_refs SET last_access = ?
		WHERE ref = ? AND last_access > ? RETURNING original_ct`,
		now.Format(mappingTimeLayout), ref, now.Add(-mappingTTL).Format(mappingTimeLayout))
	var ciphertext []byte
	if err := row.Scan(&ciphertext); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MappingLookup{}, nil
		}
		return MappingLookup{}, fmt.Errorf("查询拦截原文引用失败: %w", err)
	}
	original, err := s.decrypt(ciphertext)
	if err != nil {
		return MappingLookup{}, fmt.Errorf("解密拦截原文引用失败: %w", err)
	}
	return MappingLookup{Found: true, Placeholder: ref, Original: string(original)}, nil
}

func (s *MappingStore) purgeAuditSecrets(ctx context.Context, cutoff string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM audit_secret_refs WHERE last_access <= ?`, cutoff); err != nil {
		return fmt.Errorf("清理过期拦截原文引用失败: %w", err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_secret_refs`).Scan(&count); err != nil {
		return fmt.Errorf("统计拦截原文引用行数失败: %w", err)
	}
	if count > mappingMaxRows {
		excess := count - mappingMaxRows
		if _, err := s.db.ExecContext(ctx, `DELETE FROM audit_secret_refs WHERE ref IN (
			SELECT ref FROM audit_secret_refs ORDER BY last_access ASC, rowid ASC LIMIT ?)`, excess); err != nil {
			return fmt.Errorf("清理超额拦截原文引用失败: %w", err)
		}
	}
	return nil
}

func (s *MappingStore) hmacAuditOriginal(original string) []byte {
	mac := hmac.New(sha256.New, s.macKey[:])
	mac.Write([]byte("audit\x00"))
	mac.Write([]byte(original))
	return mac.Sum(nil)
}

func (s *MappingStore) buildAuditSecretRef(kind string, digest []byte) string {
	token := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:8])
	return auditSecretRefPrefix + kind + "_" + token + "_END"
}
