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
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"
)

var (
	gzipWriterPool = sync.Pool{
		New: func() interface{} {
			return gzip.NewWriter(io.Discard)
		},
	}
	gzipReaderPool sync.Pool
	bodyBufPool    = sync.Pool{
		New: func() interface{} {
			return new(bytes.Buffer)
		},
	}
	emptyGzipStream []byte
)

func init() {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if err := w.Close(); err != nil {
		panic(err)
	}
	emptyGzipStream = b.Bytes()
}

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
	maxPooledBodyBuf    = 512 << 10

	bodyEncodingRaw  = ""
	bodyEncodingGzip = "gzip"

	maxDeltaBaseCache      = 32
	maxDeltaBaseCacheBytes = 8 << 20
	deltaBaseIdleTTL       = 15 * time.Second
)

type cachedDeltaBase struct {
	requestID string
	hash      string
	body      string
}

func (s *Store) rememberDeltaBaseLocked(requestID, hash, body string) {
	if s == nil || requestID == "" || hash == "" || len(body) < minDeltaBaseBytes || len(body) > 1<<20 {
		return
	}
	for i := range s.deltaBases {
		if s.deltaBases[i].requestID == requestID {
			s.deltaBaseBytes -= len(s.deltaBases[i].body)
			copy(s.deltaBases[i:], s.deltaBases[i+1:])
			s.deltaBases[len(s.deltaBases)-1] = cachedDeltaBase{requestID: requestID, hash: hash, body: body}
			s.deltaBaseBytes += len(body)
			s.evictDeltaBasesLocked()
			return
		}
	}
	s.deltaBases = append(s.deltaBases, cachedDeltaBase{requestID: requestID, hash: hash, body: body})
	s.deltaBaseBytes += len(body)
	s.evictDeltaBasesLocked()
}

func (s *Store) evictDeltaBasesLocked() {
	evict := 0
	for len(s.deltaBases)-evict > 1 &&
		(len(s.deltaBases)-evict > maxDeltaBaseCache || s.deltaBaseBytes > maxDeltaBaseCacheBytes) {
		s.deltaBaseBytes -= len(s.deltaBases[evict].body)
		s.deltaBases[evict] = cachedDeltaBase{}
		evict++
	}
	if evict > 0 {
		remaining := copy(s.deltaBases, s.deltaBases[evict:])
		clear(s.deltaBases[remaining:])
		s.deltaBases = s.deltaBases[:remaining]
	}
}

func (s *Store) lookupDeltaBaseLocked(requestID string) (string, string, bool) {
	if s == nil || requestID == "" {
		return "", "", false
	}
	for i := len(s.deltaBases) - 1; i >= 0; i-- {
		if s.deltaBases[i].requestID == requestID {
			cached := s.deltaBases[i]
			// 命中不删除，移至尾部（MRU），使同请求重试与多轮故障转移仍能命中内存基准；
			// 空闲 deltaBaseIdleTTL 或事务回滚时统一清空。
			if i != len(s.deltaBases)-1 {
				copy(s.deltaBases[i:], s.deltaBases[i+1:])
				s.deltaBases[len(s.deltaBases)-1] = cached
			}
			return cached.hash, cached.body, true
		}
	}
	return "", "", false
}

func (s *Store) clearDeltaBases() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.clearDeltaBasesLocked()
	s.mu.Unlock()
}

func (s *Store) clearDeltaBasesLocked() {
	clear(s.deltaBases)
	s.deltaBases = nil
	s.deltaBaseBytes = 0
}

func (s *Store) hasDeltaBases() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	has := len(s.deltaBases) > 0
	s.mu.Unlock()
	return has
}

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
			extras = ", r.body_hash, b.body, b.base_hash, b.prefix_runes, b.suffix_runes, b.encoding, bb.body, bb.encoding"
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
// encoding 列 NOT NULL，LEFT JOIN 后为 NULL 即表示对应正文行不存在。
type bodyColumns struct {
	bodyHash     sql.NullString
	storedBody   []byte
	baseHash     sql.NullString
	prefixRunes  sql.NullInt64
	suffixRunes  sql.NullInt64
	encoding     sql.NullString
	baseBody     []byte
	baseEncoding sql.NullString
}

func (s *Store) scanTrafficRow(scanner rowScanner) (TrafficLog, error) {
	var entry TrafficLog
	var streamValue, truncatedValue int
	targets := []any{
		&entry.ID, &entry.UnixMilli, &entry.Timestamp, &entry.RequestID, &entry.AttemptID,
		&entry.Phase, &entry.APIType, &entry.Method, &entry.URL, &entry.StatusCode,
		&streamValue, &entry.HeadersJSON, &entry.Body, &truncatedValue, &entry.OriginalBytes, &entry.BodyState,
	}
	var columns bodyColumns
	if s.bodyParts {
		targets = append(targets, &columns.bodyHash, &columns.storedBody, &columns.baseHash,
			&columns.prefixRunes, &columns.suffixRunes, &columns.encoding, &columns.baseBody, &columns.baseEncoding)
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
	if !c.encoding.Valid {
		return "", fmt.Errorf("日志正文记录丢失：引用 %q 指向的正文不存在", c.bodyHash.String)
	}
	middle, err := decodeStoredBody(c.storedBody, c.encoding.String)
	if err != nil {
		return "", fmt.Errorf("读取正文 %s 失败: %w", c.bodyHash.String, err)
	}
	if c.baseHash.String == "" {
		return middle, nil
	}
	if !c.baseEncoding.Valid {
		return "", fmt.Errorf("日志正文记录丢失：差分 %q 的基准 %q 不存在", c.bodyHash.String, c.baseHash.String)
	}
	base, err := decodeStoredBody(c.baseBody, c.baseEncoding.String)
	if err != nil {
		return "", fmt.Errorf("读取正文差分的基准 %s 失败: %w", c.baseHash.String, err)
	}
	prefix, suffix := c.prefixRunes.Int64, c.suffixRunes.Int64
	runeCount := int64(utf8.RuneCountInString(base))
	if prefix < 0 || suffix < 0 || prefix > runeCount-suffix {
		return "", fmt.Errorf("正文差分范围损坏：前缀 %d、后缀 %d、基准 %d 字符", prefix, suffix, runeCount)
	}
	// 只将字符数换算成字节边界，保留旧差分行里的原始字节。
	start, end := 0, len(base)
	for range prefix {
		_, size := utf8.DecodeRuneInString(base[start:])
		start += size
	}
	for range suffix {
		_, size := utf8.DecodeLastRuneInString(base[:end])
		end -= size
	}
	return base[:start] + middle + base[end:], nil
}

// encodeStoredBody 压缩正文；压缩没有收益时保留原文，编码名留空。
func encodeStoredBody(body []byte) ([]byte, string, error) {
	if len(body) < minCompressedBodyBytes {
		return body, bodyEncodingRaw, nil
	}
	buf := bodyBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	if want := len(body) / 2; buf.Cap() < want {
		buf.Grow(want)
	}
	writer := gzipWriterPool.Get().(*gzip.Writer)
	writer.Reset(buf)
	_, err := writer.Write(body)
	if err == nil {
		err = writer.Close()
	}
	writer.Reset(io.Discard)
	gzipWriterPool.Put(writer)
	if err != nil {
		recycleBodyBuf(buf)
		return nil, "", fmt.Errorf("压缩日志正文失败: %w", err)
	}
	if buf.Len() >= len(body) {
		recycleBodyBuf(buf)
		return body, bodyEncodingRaw, nil
	}
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	recycleBodyBuf(buf)
	return out, bodyEncodingGzip, nil
}

func recycleBodyBuf(buf *bytes.Buffer) {
	if buf == nil {
		return
	}
	if buf.Cap() <= maxPooledBodyBuf {
		buf.Reset()
		bodyBufPool.Put(buf)
	}
}

func decodeStoredBody(raw []byte, encoding string) (string, error) {
	switch encoding {
	case bodyEncodingRaw:
		return string(raw), nil
	case bodyEncodingGzip:
		var reader *gzip.Reader
		var err error
		if pooled := gzipReaderPool.Get(); pooled != nil {
			reader = pooled.(*gzip.Reader)
			err = reader.Reset(bytes.NewReader(raw))
		} else {
			reader, err = gzip.NewReader(bytes.NewReader(raw))
		}
		if err != nil {
			if reader != nil && reader.Reset(bytes.NewReader(emptyGzipStream)) == nil {
				gzipReaderPool.Put(reader)
			}
			return "", fmt.Errorf("解压日志正文失败: %w", err)
		}
		defer func() {
			_ = reader.Close()
			// 重置到静态空 gzip 流，释放对 raw 大缓冲的引用后再回收到对象池。
			if reader.Reset(bytes.NewReader(emptyGzipStream)) == nil {
				gzipReaderPool.Put(reader)
			}
		}()
		out := bodyBufPool.Get().(*bytes.Buffer)
		out.Reset()
		if want := min(len(raw)*3, maxDecodedBodyBytes); out.Cap() < want {
			out.Grow(want)
		}
		written, err := io.Copy(out, io.LimitReader(reader, maxDecodedBodyBytes+1))
		if err != nil {
			recycleBodyBuf(out)
			return "", fmt.Errorf("读取压缩日志正文失败: %w", err)
		}
		if written > maxDecodedBodyBytes {
			recycleBodyBuf(out)
			return "", fmt.Errorf("解压后的日志正文超过 %d 字节上限", maxDecodedBodyBytes)
		}
		result := out.String()
		recycleBodyBuf(out)
		return result, nil
	default:
		return "", fmt.Errorf("未知的日志正文编码 %q", encoding)
	}
}

// sharedBodyDelta 计算正文相对基准的公共前后缀，并裁剪到合法 UTF-8 边界。
// 共享部分不足一半或太短时不建差分，避免为微小重合增加一次关联查询。
func sharedBodyDelta(base, body string) (bodyDelta, []byte, bool) {
	if len(body) < minDeltaBaseBytes || len(base) < minDeltaBaseBytes || !utf8.ValidString(base) || !utf8.ValidString(body) {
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
	// 前后缀可能停在多字节字符中间；把边界退回字符起点，保证 rune 计数与还原一致。
	for prefix > 0 && prefix < len(body) && !utf8.RuneStart(body[prefix]) {
		prefix--
	}
	for suffix > 0 && !utf8.RuneStart(body[len(body)-suffix]) {
		suffix--
	}
	// 完全相同的正文由全文哈希去重；上游只删掉一段时中间段为空，仍建差分。
	if base == body || prefix+suffix < minDeltaSharedBytes || (prefix+suffix)*2 <= len(body) {
		return bodyDelta{}, nil, false
	}
	delta := bodyDelta{
		prefixRunes: utf8.RuneCountInString(body[:prefix]),
		suffixRunes: utf8.RuneCountInString(body[len(body)-suffix:]),
	}
	return delta, []byte(body[prefix : len(body)-suffix]), true
}

// loadDeltaBase 取同一请求的客户端正文作为差分基准；只接受自身不是差分的完整行。
func loadDeltaBase(ctx context.Context, tx *sql.Tx, requestID string) (string, string, bool, error) {
	if requestID == "" {
		return "", "", false, nil
	}
	var (
		hash, encoding string
		raw            []byte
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
	body, err := decodeStoredBody(raw, encoding)
	if err != nil {
		// 基准损坏每次重试都会重现；若返回错误，整批日志会被永久重试卡住。
		// 差分只是存储优化，报告后本条按完整正文保存，内容仍然正确。
		fmt.Fprintf(os.Stderr, "[Logger-Write] 正文差分基准 %s 无法读取，本条按完整正文保存: %v\n", hash, err)
		return "", "", false, nil
	}
	return hash, body, true, nil
}

// deltaHashPrefix 让差分行的键与完整正文的键（纯十六进制 sha256）不相交，
// 客户端无法构造一份完整正文去占用某个差分的键。
const deltaHashPrefix = "d1:"

// bodyRecord 是一条大正文实际入库的形态。
type bodyRecord struct {
	hash     string
	stored   []byte
	encoding string
	delta    bodyDelta
}

// buildBodyRecord 决定大正文的入库形态：与同请求客户端正文高度重合时只存中间段，再按长度压缩。
// 完整正文沿用全文哈希继续按内容去重；差分行的键由基准、边界和中间段原文决定，与压缩结果无关。
func buildBodyRecord(ctx context.Context, tx *sql.Tx, store *Store, traffic TrafficLog, fullHash string) (bodyRecord, error) {
	record := bodyRecord{hash: fullHash}
	var payload []byte
	usedDelta := false
	if traffic.Phase == PhaseUpstreamRequest {
		baseHash, baseBody, found := store.lookupDeltaBaseLocked(traffic.RequestID)
		var err error
		if !found {
			baseHash, baseBody, found, err = loadDeltaBase(ctx, tx, traffic.RequestID)
			if err != nil {
				return bodyRecord{}, err
			}
		}
		if found {
			if delta, middle, ok := sharedBodyDelta(baseBody, traffic.Body); ok {
				delta.baseHash = baseHash
				digest := sha256.New()
				var headerBuf [128]byte
				hdr := append(headerBuf[:0], baseHash...)
				hdr = append(hdr, '|')
				hdr = strconv.AppendInt(hdr, int64(delta.prefixRunes), 10)
				hdr = append(hdr, '|')
				hdr = strconv.AppendInt(hdr, int64(delta.suffixRunes), 10)
				hdr = append(hdr, '|')
				_, _ = digest.Write(hdr)
				_, _ = digest.Write(middle)
				var sum [sha256.Size]byte
				record.hash = deltaHashPrefix + hex.EncodeToString(digest.Sum(sum[:0]))
				record.delta, payload = delta, middle
				usedDelta = true
			}
		}
	}
	if !usedDelta {
		// 压缩路径只读入参，用只读视图避免对 1MB 正文先拷贝再压缩；
		// 若最终未压缩，再拷出独立切片供 SQLite 绑定。
		view := unsafe.Slice(unsafe.StringData(traffic.Body), len(traffic.Body))
		var err error
		record.stored, record.encoding, err = encodeStoredBody(view)
		if err != nil {
			return record, err
		}
		if record.encoding == bodyEncodingRaw {
			record.stored = []byte(traffic.Body)
		}
		return record, nil
	}
	var err error
	record.stored, record.encoding, err = encodeStoredBody(payload)
	return record, err
}
