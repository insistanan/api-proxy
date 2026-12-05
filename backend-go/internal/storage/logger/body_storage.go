// 正文引用只影响存储；Web 与 CLI 始终读取还原后的独立正文。
package logger

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

const (
	// 小于该长度的正文内联在 traffic_logs.body，不建内容寻址行。
	minExternalBodyBytes = 4096
	// 达到该长度才压缩：小正文不值得付 gzip 头与解压开销。
	minCompressedBodyBytes = 16 << 10
	// 差分只对上游请求尝试：同请求的客户端正文通常是它的超集。
	minDeltaBaseBytes   = 8 << 10
	minDeltaSharedBytes = 4 << 10
	// 解压结果上限，防止损坏数据被解释成超大正文。
	maxDecodedBodyBytes = 8 << 20

	bodyEncodingRaw  = ""
	bodyEncodingGzip = "gzip"
)

// bodyDelta 描述一条正文相对基准正文的公共前后缀（按 rune 计）。
type bodyDelta struct {
	baseHash    string
	prefixRunes int
	suffixRunes int
}

func (s *Store) trafficSelect() string {
	body := "t.body"
	join := ""
	state := "''"
	extras := ""
	if s.bodyStates {
		join = " LEFT JOIN traffic_body_state bs ON bs.traffic_id = t.id"
		state = "COALESCE(bs.state, '')"
	}
	if s.bodyRefs {
		join += " LEFT JOIN traffic_body_refs r ON r.traffic_id = t.id LEFT JOIN traffic_bodies b ON b.body_hash = r.body_hash"
		if s.bodyParts {
			// 差分行需要同时取到基准行；引用存在时正文交给 Go 还原，内联行直接用 t.body。
			// 引用存在而正文丢失（b 行缺失）时 body_hash 仍有效、基准列为 NULL，还原会明确报错。
			body = "CASE WHEN r.traffic_id IS NULL THEN t.body ELSE '' END"
			join += " LEFT JOIN traffic_bodies bb ON bb.body_hash = b.base_hash"
			extras = ", r.body_hash, b.body, b.base_hash, b.prefix_runes, b.suffix_runes, b.encoding, bb.body, bb.encoding, " +
				"CASE WHEN b.body_hash IS NULL THEN 0 ELSE 1 END, CASE WHEN bb.body_hash IS NULL THEN 0 ELSE 1 END"
		} else {
			// 旧库没有差分层列：直接由 SQL 取内容寻址正文，保持原有读取语义。
			body = "CASE WHEN r.traffic_id IS NULL THEN t.body ELSE b.body END"
		}
	}
	return `SELECT t.id, t.unix_milli, t.timestamp, t.request_id, t.attempt_id, t.phase, t.api_type, t.method, t.url,
		t.status_code, t.stream, t.headers_json, ` + body + `, t.truncated, t.original_bytes, ` + state + extras + ` FROM traffic_logs t` + join
}

// rowScanner 抽象 *sql.Rows 的读取，三个查询入口共用同一套正文还原逻辑。
type rowScanner interface {
	Scan(dest ...any) error
}

// bodyColumns 保存差分层额外取回的列；bodyHash 为 NULL 表示该行正文内联在 traffic_logs。
type bodyColumns struct {
	bodyHash     sql.NullString
	storedBody   []byte
	baseHash     sql.NullString
	prefixRunes  sql.NullInt64
	suffixRunes  sql.NullInt64
	encoding     sql.NullString
	baseBody     []byte
	baseEncoding sql.NullString
	bodyExists   int
	baseExists   int
}

func (s *Store) scanTrafficRow(scanner rowScanner) (TrafficLog, error) {
	var entry TrafficLog
	var streamValue, truncatedValue int
	targets := []any{
		&entry.ID, &entry.UnixMilli, &entry.Timestamp, &entry.RequestID, &entry.AttemptID,
		&entry.Phase, &entry.APIType, &entry.Method, &entry.URL, &entry.StatusCode,
		&streamValue, &entry.HeadersJSON, nil, &truncatedValue, &entry.OriginalBytes, &entry.BodyState,
	}
	var columns bodyColumns
	if s.bodyParts {
		targets[12] = &entry.Body
		targets = append(targets, &columns.bodyHash, &columns.storedBody, &columns.baseHash,
			&columns.prefixRunes, &columns.suffixRunes, &columns.encoding, &columns.baseBody, &columns.baseEncoding,
			&columns.bodyExists, &columns.baseExists)
	} else {
		targets[12] = &entry.Body
	}
	if err := scanner.Scan(targets...); err != nil {
		return entry, err
	}
	if s.bodyParts {
		body, err := columns.resolve(entry.Body)
		if err != nil {
			return entry, err
		}
		entry.Body = body
	}
	entry.Stream = streamValue != 0
	entry.Truncated = truncatedValue != 0
	return entry, nil
}

// resolve 把差分行与基准行拼回完整正文；inlineBody 是 traffic_logs.body 的内联副本。
func (c bodyColumns) resolve(inlineBody string) (string, error) {
	if !c.bodyHash.Valid {
		return inlineBody, nil
	}
	// 外部正文至少 4 KiB，读取到 NULL 说明引用指向的正文行已丢失，必须显式报错。
	if c.bodyExists == 0 {
		return "", fmt.Errorf("日志正文记录丢失：引用 %q 指向的正文不存在", c.bodyHash.String)
	}
	middle, err := decodeStoredBody(c.storedBody, c.encoding.String)
	if err != nil {
		return "", fmt.Errorf("读取正文 %s 失败: %w", c.bodyHash.String, err)
	}
	if !c.baseHash.Valid || c.baseHash.String == "" {
		return middle, nil
	}
	if c.baseExists == 0 {
		return "", fmt.Errorf("日志正文记录丢失：差分 %q 的基准 %q 不存在", c.bodyHash.String, c.baseHash.String)
	}
	base, err := decodeStoredBody(c.baseBody, c.baseEncoding.String)
	if err != nil {
		return "", fmt.Errorf("读取正文差分的基准 %s 失败: %w", c.baseHash.String, err)
	}
	baseRunes := []rune(base)
	prefix, suffix := c.prefixRunes.Int64, c.suffixRunes.Int64
	if prefix < 0 || suffix < 0 || prefix+suffix > int64(len(baseRunes)) {
		return "", fmt.Errorf("正文差分范围损坏：前缀 %d、后缀 %d、基准 %d 字符", prefix, suffix, len(baseRunes))
	}
	return string(baseRunes[:prefix]) + middle + string(baseRunes[int64(len(baseRunes))-suffix:]), nil
}

// encodeStoredBody 压缩正文；压缩没有收益时保留原文，编码名留空。
func encodeStoredBody(body []byte) ([]byte, string, error) {
	if len(body) < minCompressedBodyBytes {
		return body, bodyEncodingRaw, nil
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 2)
	writer, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil, "", fmt.Errorf("初始化日志正文压缩失败: %w", err)
	}
	if _, err := writer.Write(body); err != nil {
		return nil, "", fmt.Errorf("压缩日志正文失败: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("结束日志正文压缩失败: %w", err)
	}
	if buf.Len() >= len(body) {
		return body, bodyEncodingRaw, nil
	}
	return buf.Bytes(), bodyEncodingGzip, nil
}

func decodeStoredBody(raw []byte, encoding string) (string, error) {
	switch encoding {
	case bodyEncodingRaw:
		return string(raw), nil
	case bodyEncodingGzip:
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return "", fmt.Errorf("解压日志正文失败: %w", err)
		}
		defer func() { _ = reader.Close() }()
		var out bytes.Buffer
		out.Grow(min(len(raw)*3, maxDecodedBodyBytes))
		written, err := io.Copy(&out, io.LimitReader(reader, maxDecodedBodyBytes+1))
		if err != nil {
			return "", fmt.Errorf("读取压缩日志正文失败: %w", err)
		}
		if written > maxDecodedBodyBytes {
			return "", fmt.Errorf("解压后的日志正文超过 %d 字节上限", maxDecodedBodyBytes)
		}
		return out.String(), nil
	default:
		return "", fmt.Errorf("未知的日志正文编码 %q", encoding)
	}
}

// sharedBodyDelta 计算正文相对基准的公共前后缀，并裁剪到合法 UTF-8 边界。
// 共享部分不足一半或太短时不建差分，避免为微小重合增加一次关联查询。
func sharedBodyDelta(base, body string) (bodyDelta, []byte, bool) {
	if len(body) < minDeltaBaseBytes || len(base) < minDeltaBaseBytes {
		return bodyDelta{}, nil, false
	}
	limit := min(len(base), len(body))
	prefix := 0
	for prefix < limit && base[prefix] == body[prefix] {
		prefix++
	}
	suffix := 0
	maxSuffix := limit - prefix
	for suffix < maxSuffix && base[len(base)-1-suffix] == body[len(body)-1-suffix] {
		suffix++
	}
	// 前缀可能停在一个多字节字符中间；把边界退回字符起点，保证 rune 计数与 SQL 还原一致。
	if prefix < len(body) {
		for prefix > 0 && !utf8.RuneStart(body[prefix]) {
			prefix--
		}
	}
	if suffix > 0 && suffix < len(body) {
		for suffix > 0 && !utf8.RuneStart(body[len(body)-suffix]) {
			suffix--
		}
	}
	if prefix+suffix < minDeltaSharedBytes || (prefix+suffix)*2 <= len(body) || prefix+suffix == len(body) {
		return bodyDelta{}, nil, false
	}
	delta := bodyDelta{
		prefixRunes: utf8.RuneCountInString(body[:prefix]),
		suffixRunes: utf8.RuneCountInString(body[len(body)-suffix:]),
	}
	if suffix == 0 {
		delta.suffixRunes = 0
	}
	return delta, []byte(body[prefix : len(body)-suffix]), true
}

// loadDeltaBase 取同一请求的客户端正文作为差分基准；只接受未压缩、自身不是差分的完整行。
func loadDeltaBase(ctx context.Context, tx *sql.Tx, requestID string) (string, string, bool, error) {
	if requestID == "" {
		return "", "", false, nil
	}
	var (
		hash     string
		raw      []byte
		encoding sql.NullString
	)
	err := tx.QueryRowContext(ctx, `SELECT b.body_hash, b.body, b.encoding FROM traffic_logs t
		JOIN traffic_body_refs r ON r.traffic_id = t.id
		JOIN traffic_bodies b ON b.body_hash = r.body_hash
		WHERE t.request_id = ? AND t.phase = ? AND b.base_hash = ''
		ORDER BY t.id DESC LIMIT 1`, requestID, PhaseClientRequest).Scan(&hash, &raw, &encoding)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("查询正文差分基准失败: %w", err)
	}
	body, err := decodeStoredBody(raw, encoding.String)
	if err != nil {
		return "", "", false, fmt.Errorf("读取正文差分基准 %s 失败: %w", hash, err)
	}
	return hash, body, true, nil
}

// bodyDeltaHashDomain 把"差分的中间段"与完整正文的哈希空间隔开，避免同一段字节
// 既是完整正文又是差分中段时相互覆盖。
const bodyDeltaHashDomain = "traffic-body-delta-v1:"

// buildBodyRecord 决定大正文的入库形态：与同请求客户端正文高度重合时只存中间段，再按长度压缩。
// 返回实际入库的字节与内容地址；差分行用领域前缀哈希，完整正文仍用全文哈希。
func buildBodyRecord(ctx context.Context, tx *sql.Tx, traffic TrafficLog, fullHash string) (stored []byte, storedHash string, delta bodyDelta, encoding string, err error) {
	payload := []byte(traffic.Body)
	if traffic.Phase == PhaseUpstreamRequest && fullHash != "" {
		baseHash, baseBody, found, baseErr := loadDeltaBase(ctx, tx, traffic.RequestID)
		if baseErr != nil {
			return nil, "", bodyDelta{}, "", baseErr
		}
		if found {
			if candidate, middle, ok := sharedBodyDelta(baseBody, traffic.Body); ok {
				candidate.baseHash = baseHash
				delta, payload = candidate, middle
			}
		}
	}
	stored, encoding, err = encodeStoredBody(payload)
	if err != nil {
		return nil, "", bodyDelta{}, "", err
	}
	if delta.baseHash == "" {
		// 无差分（含内容完全相同）时沿用全文哈希，继续按内容去重。
		return stored, fullHash, delta, encoding, nil
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "%s%s|%d|%d|%s|", bodyDeltaHashDomain, delta.baseHash, delta.prefixRunes, delta.suffixRunes, encoding)
	digest.Write(stored)
	return stored, hex.EncodeToString(digest.Sum(nil)), delta, encoding, nil
}
