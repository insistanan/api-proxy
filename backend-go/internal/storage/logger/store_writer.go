// 日志写入队列：背压、批处理与错误通知，队列和关闭责任仍由 Store 持有。
package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"os"
	"time"
)

// enqueue 对条数和字节数同时施加背压；拥堵超过预算后明确拒绝新记录并计数。
// 已接收的日志仍保留并重试，避免日志拥堵无限阻塞请求转发。
func (s *Store) enqueue(item queuedWrite) error {
	ctx, cancel := context.WithTimeout(context.Background(), logEnqueueTimeout)
	defer cancel()
	return s.enqueueContext(ctx, item)
}

func (s *Store) enqueueContext(ctx context.Context, item queuedWrite) (err error) {
	if s == nil || s.readOnly {
		return fmt.Errorf("日志存储不可写")
	}
	defer func() {
		if err != nil && item.kind != writeFlush {
			s.queueMu.Lock()
			s.queueStatus.RejectedWrites++
			s.queueStatus.LastRejectedAt = time.Now().UTC().Format(time.RFC3339Nano)
			s.queueStatus.LastRejectedError = err.Error()
			s.queueMu.Unlock()
		}
	}()
	item.bytes = queuedWriteBytes(item)
	if item.bytes > maxQueuedLogBytes {
		return fmt.Errorf("单条日志超过 %d MiB 缓冲上限", maxQueuedLogBytes>>20)
	}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("日志入队等待中断，当前记录未接收: %w", err)
		}
		s.queueMu.Lock()
		if s.closed {
			s.queueMu.Unlock()
			return fmt.Errorf("日志存储已关闭")
		}
		if err := s.writeErr; err != nil {
			s.queueMu.Unlock()
			return fmt.Errorf("日志存储故障，当前入队项未接收；已接收记录仍会重试: %w", err)
		}
		if len(s.queue) < cap(s.queue) && s.queueStatus.PendingEntries < cap(s.queue) && s.queueBytes+item.bytes <= maxQueuedLogBytes {
			s.queueBytes += item.bytes
			if item.kind != writeFlush {
				s.queueStatus.AcceptedWrites++
				s.queueStatus.PendingEntries++
			}
			if item.flushDone != nil {
				s.flushWaiters[item.flushDone] = struct{}{}
			}
			s.queue <- item
			s.queueMu.Unlock()
			return nil
		}
		ready := s.spaceReady
		s.queueMu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
			return fmt.Errorf("日志队列拥堵，当前记录未接收: %w", ctx.Err())
		}
	}
}

func (s *Store) writeLoop() {
	defer s.wg.Done()
	defer s.clearDeltaBases()
	batch := make([]queuedWrite, 0, maxWriteBatchEntries)
	idleTimer := time.NewTimer(deltaBaseIdleTTL)
	if !idleTimer.Stop() {
		select {
		case <-idleTimer.C:
		default:
		}
	}
	defer idleTimer.Stop()
	timerArmed := false
	for {
		var first queuedWrite
		// 非阻塞快取下一条记录，高吞吐时避免反复重置定时器与获取 deltaBases 锁。
		select {
		case first = <-s.queue:
		default:
			if s.hasDeltaBases() {
				if !timerArmed {
					idleTimer.Reset(deltaBaseIdleTTL)
					timerArmed = true
				}
				select {
				case first = <-s.queue:
					if !idleTimer.Stop() {
						select {
						case <-idleTimer.C:
						default:
						}
					}
					timerArmed = false
				case <-idleTimer.C:
					timerArmed = false
					s.clearDeltaBases()
					continue
				case <-s.done:
					if !idleTimer.Stop() {
						select {
						case <-idleTimer.C:
						default:
						}
					}
					timerArmed = false
					select {
					case first = <-s.queue:
					default:
						return
					}
				}
			} else {
				select {
				case first = <-s.queue:
				case <-s.done:
					select {
					case first = <-s.queue:
					default:
						return
					}
				}
			}
		}
		batch = append(batch[:0], first)
		batchBytes := first.bytes
	collect:
		for len(batch) < maxWriteBatchEntries && batchBytes < maxWriteBatchBytes && batch[len(batch)-1].kind != writeFlush {
			select {
			case item := <-s.queue:
				batch = append(batch, item)
				batchBytes += item.bytes
			default:
				break collect
			}
		}
		err := s.writeBatchWithRetry(batch)
		s.completeBatch(batch, err)
		// 重试和通知已结束，清除复用数组，避免空闲写入循环保留旧正文。
		clear(batch)
		batch = batch[:0]
		if err != nil {
			// 只有关闭期间仍无法落库才结束重试；Close 返回错误并释放内存。
			for {
				select {
				case item := <-s.queue:
					s.completeBatch([]queuedWrite{item}, err)
				default:
					return
				}
			}
		}
	}
}

func (s *Store) writeBatchWithRetry(batch []queuedWrite) error {
	// 只在后台解析一次，避开请求协程以及 SQLite 写锁和事务。
	for i := range batch {
		if batch[i].kind == writeTraffic {
			batch[i].traffic.toolObservations = extractToolObservations(batch[i].traffic)
		}
	}
	for {
		err := s.applyBatch(batch)
		s.queueMu.Lock()
		if err == nil {
			recovered := s.writeErr != nil
			if recovered {
				s.queueStatus.WriteRecoveries++
				s.queueStatus.LastRecoveryAt = time.Now().UTC().Format(time.RFC3339Nano)
			}
			s.writeErr = nil
			s.notifySpaceLocked()
			s.queueMu.Unlock()
			if recovered {
				fmt.Fprintln(os.Stderr, "[Logger-Recovery] 日志数据库已恢复，继续写入已接收的日志")
			}
			return nil
		}
		s.writeErr = fmt.Errorf("日志批次暂未落库，将保留缓冲并重试: %w", err)
		s.queueStatus.WriteFailures++
		s.queueStatus.LastWriteFailureAt = time.Now().UTC().Format(time.RFC3339Nano)
		err = s.writeErr
		for done := range s.flushWaiters {
			done <- err
			delete(s.flushWaiters, done)
		}
		s.notifySpaceLocked()
		s.queueMu.Unlock()
		s.reportError(err)
		timer := time.NewTimer(time.Second)
		select {
		case <-s.done:
			timer.Stop()
			err = fmt.Errorf("关闭日志存储时仍有记录未落库: %w", err)
			s.queueMu.Lock()
			s.writeErr = err
			s.queueMu.Unlock()
			return err
		case <-timer.C:
		}
	}
}

func (s *Store) notifySpaceLocked() {
	close(s.spaceReady)
	s.spaceReady = make(chan struct{})
}

// applyBatch / VACUUM 必须整段占用写连接；cleanupLoop 的自动清理同样串行化，避免交错。
func (s *Store) applyBatch(batch []queuedWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(batch)
}

func (s *Store) applyBatchLocked(batch []queuedWrite) (err error) {
	defer func() {
		if err != nil {
			// 缓存可能来自当前未提交事务，回滚后不能再用作差分基准。
			s.clearDeltaBasesLocked()
		}
	}()
	if len(batch) == 1 && batch[0].kind == writeFlush {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始日志写入事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	statements := make(map[string]*sql.Stmt, 8)
	defer func() {
		for _, statement := range statements {
			_ = statement.Close()
		}
	}()
	requestIDs := make(map[string]struct{})
	for _, item := range batch {
		if err := s.applyLogWriteLocked(ctx, tx, statements, item); err != nil {
			return err
		}
		if item.kind == writeTraffic && item.traffic.RequestID != "" {
			requestIDs[item.traffic.RequestID] = struct{}{}
		}
		if item.kind == writeRequest && item.request.RequestID != "" {
			requestIDs[item.request.RequestID] = struct{}{}
		}
	}
	ids := make([]string, 0, len(requestIDs))
	for id := range requestIDs {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		if err := refreshRequestIndex(ctx, tx, ids); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE log_index_state SET
			traffic_id = COALESCE((SELECT MAX(id) FROM traffic_logs), 0),
			request_id = COALESCE((SELECT MAX(id) FROM request_logs), 0) WHERE singleton = 1`); err != nil {
			return fmt.Errorf("保存日志索引进度失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交日志写入事务失败: %w", err)
	}
	return nil
}

// 语句只在当前批次事务内复用，提交或回滚后统一关闭，不持有正文参数。
func execLogWrite(ctx context.Context, tx *sql.Tx, statements map[string]*sql.Stmt, query string, args ...any) (sql.Result, error) {
	statement := statements[query]
	if statement == nil {
		var err error
		statement, err = tx.PrepareContext(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("准备日志写入语句失败: %w", err)
		}
		statements[query] = statement
	}
	return statement.ExecContext(ctx, args...)
}

func (s *Store) applyLogWriteLocked(ctx context.Context, tx *sql.Tx, statements map[string]*sql.Stmt, item queuedWrite) error {
	var query string
	var args []any
	var bodyHash string
	switch item.kind {
	case writeFlush:
		return nil
	case writeApp:
		query = `INSERT INTO app_logs (unix_milli, timestamp, tag, message) VALUES (?, ?, ?, ?)`
		args = []any{item.app.UnixMilli, item.app.Timestamp, item.app.Tag, item.app.Message}
	case writeTraffic:
		storedBody := item.traffic.Body
		// 小型元数据保持内联；大型正文按内容寻址，轮次间不建立依赖链。
		if len(storedBody) >= minExternalBodyBytes && item.traffic.Phase != PhaseRequestStart && item.traffic.Phase != PhaseRequestEnd {
			bodyHash = logbody.HashLogText(storedBody)
			storedBody = ""
		}
		streamValue := 0
		if item.traffic.Stream {
			streamValue = 1
		}
		truncatedValue := 0
		if item.traffic.Truncated {
			truncatedValue = 1
		}
		query = `INSERT INTO traffic_logs (
			unix_milli, timestamp, request_id, attempt_id, phase, api_type, method, url,
			status_code, stream, headers_json, body, truncated, original_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		args = []any{
			item.traffic.UnixMilli, item.traffic.Timestamp, item.traffic.RequestID, item.traffic.AttemptID,
			item.traffic.Phase, item.traffic.APIType, item.traffic.Method, item.traffic.URL,
			item.traffic.StatusCode, streamValue, item.traffic.HeadersJSON, storedBody,
			truncatedValue, item.traffic.OriginalBytes,
		}
	case writeRequest:
		query = `INSERT INTO request_logs (unix_milli, timestamp, request_id, api_type, payload_json) VALUES (?, ?, ?, ?, ?)`
		args = []any{item.request.UnixMilli, item.request.Timestamp, item.request.RequestID, item.request.APIType, string(item.request.Payload)}
	default:
		return fmt.Errorf("未知日志类型 %d", item.kind)
	}
	result, err := execLogWrite(ctx, tx, statements, query, args...)
	if err != nil {
		return fmt.Errorf("写入日志类型 %d 失败: %w", item.kind, err)
	}
	if bodyHash != "" {
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取流量日志 ID 失败: %w", err)
		}
		record, err := buildBodyRecord(ctx, tx, s, item.traffic, bodyHash)
		if err != nil {
			return err
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_bodies
			(body_hash, body, created_at, base_hash, prefix_runes, suffix_runes, encoding)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(body_hash) DO NOTHING`,
			record.hash, record.stored, item.traffic.UnixMilli, record.delta.baseHash, record.delta.prefixRunes, record.delta.suffixRunes, record.encoding); err != nil {
			return fmt.Errorf("写入去重正文失败: %w", err)
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_body_refs (traffic_id, body_hash) VALUES (?, ?)`, id, record.hash); err != nil {
			return fmt.Errorf("写入正文引用失败: %w", err)
		}
		if item.traffic.Phase == PhaseClientRequest && record.delta.baseHash == "" {
			s.rememberDeltaBaseLocked(item.traffic.RequestID, record.hash, item.traffic.Body)
		}
	}
	if item.kind == writeTraffic && contentPhase(item.traffic.Phase) {
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取正文状态流量 ID 失败: %w", err)
		}
		state := item.traffic.BodyState
		if state == "" {
			state = "stored"
			if item.traffic.Truncated {
				state = "truncated"
			}
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_body_state (traffic_id, unix_milli, state) VALUES (?, ?, ?)`, id, item.traffic.UnixMilli, state); err != nil {
			return fmt.Errorf("写入正文采集状态失败: %w", err)
		}
	}
	if item.kind == writeRequest && item.request.Availability != nil {
		sample := item.request.Availability
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取可用性请求日志 ID 失败: %w", err)
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO availability_samples
			(request_log_id, unix_milli, kind, channel_id, model, candidate_id, outcome, reason, cooldown_until)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, item.request.UnixMilli, sample.Kind,
			sample.ChannelID, sample.Model, sample.CandidateID, sample.Outcome, sample.Reason, sample.CooldownUntil); err != nil {
			return fmt.Errorf("写入可用性样本失败: %w", err)
		}
	}
	if item.kind == writeTraffic {
		observations := item.traffic.toolObservations
		if len(observations) > 0 {
			id, err := result.LastInsertId()
			if err != nil {
				return fmt.Errorf("读取工具关联流量 ID 失败: %w", err)
			}
			for ordinal, observation := range observations {
				body, err := json.Marshal(observation)
				if err != nil {
					return fmt.Errorf("编码工具关联失败: %w", err)
				}
				if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO log_tool_observations (traffic_id, ordinal, request_id, call_id, payload_json) VALUES (?, ?, ?, ?, ?)`,
					id, ordinal, item.traffic.RequestID, observation.CallID, string(body)); err != nil {
					return fmt.Errorf("写入工具关联失败: %w", err)
				}
			}
		}
	}
	return nil
}

// 诊断直接写 stderr，避免重新进入日志队列；故障持续时最多每 10 秒输出一次。
func (s *Store) reportError(err error) {
	if s == nil {
		fmt.Fprintf(os.Stderr, "[Logger-Write] %v\n", err)
		return
	}
	s.diagnosticMu.Lock()
	defer s.diagnosticMu.Unlock()
	if time.Since(s.lastDiagnostic) < 10*time.Second {
		return
	}
	s.lastDiagnostic = time.Now()
	fmt.Fprintf(os.Stderr, "[Logger-Write] %v\n", err)
}
