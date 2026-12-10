package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"strings"
)

// ExtractLogRequest 提供按开始时间排序的稳定素材来源，不把 insights 类型引入日志层。
type ExtractLogRequest struct {
	Key       string
	Title     string
	StartedAt int64
	Summary   SystemLogSummary
}

func (s *Store) QueryExtractRequests(ctx context.Context, after int64, requestID string, limit int) ([]ExtractLogRequest, error) {
	if s == nil || s.readDB == nil || !s.requestIndex {
		return nil, fmt.Errorf("抽取所需的日志索引未初始化")
	}
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("抽取批次大小必须为 1 到 200")
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT i.group_key, i.started_at, i.summary_json,
		COALESCE(NULLIF(json_extract(i.summary_json, '$.promptPreview'), ''), (SELECT json_extract(title.summary_json, '$.promptPreview') FROM log_request_index title
			WHERE title.group_key=i.group_key AND COALESCE(json_extract(title.summary_json, '$.promptPreview'), '')<>''
			ORDER BY title.started_at, title.request_id LIMIT 1), '') FROM log_request_index i
		WHERE (i.started_at > ? OR (i.started_at = ? AND i.request_id > ?))
		AND i.api_type IN ('messages', 'responses', 'chat', 'gemini') ORDER BY i.started_at, i.request_id LIMIT ?`, after, after, requestID, limit)
	if err != nil {
		return nil, fmt.Errorf("读取待抽取日志索引失败: %w", err)
	}
	return sqlitedb.CollectRows(rows, []ExtractLogRequest{}, func(row sqlitedb.Scanner, item *ExtractLogRequest) error {
		var summary string
		if err := row.Scan(&item.Key, &item.StartedAt, &summary, &item.Title); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(summary), &item.Summary); err != nil {
			return fmt.Errorf("解析抽取日志摘要失败: %w", err)
		}
		return nil
	})
}

// QueryExtractInput 只加载客户端原文；超限时使用已结构化的末尾消息，不读取工具与上游请求正文。
func (s *Store) QueryExtractInput(ctx context.Context, requestID string) (*TrafficLog, error) {
	rows, err := s.readDB.QueryContext(ctx, s.trafficSelect()+` WHERE t.request_id=? AND t.phase IN ('client_request', 'client_input') ORDER BY t.id LIMIT 8`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var original, structured *TrafficLog
	for rows.Next() {
		entry, err := s.scanTrafficRow(rows)
		if err != nil {
			return nil, err
		}
		if entry.Body == "" || entry.BodyState == "expired" || entry.BodyState == "omitted" {
			continue
		}
		if entry.Phase == PhaseClientRequest {
			original = &entry
		} else {
			structured = &entry
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if original != nil && !original.Truncated {
		return original, nil
	}
	if structured != nil {
		structured.Truncated = true
		return structured, nil
	}
	return original, nil
}

// QueryExtractReply 优先读取成功的上游原始响应（JSON 或 SSE），缺失时读取合成日志。
// stream_synth 是供人阅读的文本，可能混有工具参数，不能当作协议 JSON。
func (s *Store) QueryExtractReply(ctx context.Context, requestID string) (*TrafficLog, error) {
	rows, err := s.readDB.QueryContext(ctx, s.trafficSelect()+` WHERE t.id IN (
		SELECT MAX(id) FROM traffic_logs WHERE request_id=?
		AND (phase='stream_synth' OR (phase='upstream_response' AND status_code>=200 AND status_code<300)) GROUP BY phase)
		ORDER BY CASE WHEN t.phase='upstream_response' THEN 0 ELSE 1 END`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var truncated *TrafficLog
	for rows.Next() {
		entry, err := s.scanTrafficRow(rows)
		if err != nil {
			return nil, err
		}
		if entry.Body == "" || entry.BodyState == "expired" || entry.BodyState == "omitted" {
			continue
		}
		// 旧版日志清理器曾把 data: 开头的 SSE 整段误当图片省略；正文已丢失。
		if entry.Phase == PhaseUpstreamResponse && strings.HasPrefix(entry.Body, "[omitted image;") {
			continue
		}
		if entry.Truncated {
			if truncated == nil {
				truncated = &entry
			}
			continue
		}
		return &entry, nil
	}
	return truncated, rows.Err()
}

type ExtractModelObservation struct {
	Kind, ChannelID, ChannelName, ResolvedModel, RequestedModel string
	Success                                                     bool
}

func (s *Store) QueryExtractModels(ctx context.Context, requestID string) ([]ExtractModelObservation, error) {
	return sqlitedb.QueryList(ctx, s.readDB, func(row sqlitedb.Scanner, item *ExtractModelObservation) error {
		var outcome string
		if err := row.Scan(&item.Kind, &item.ChannelID, &item.ResolvedModel, &outcome, &item.RequestedModel, &item.ChannelName); err != nil {
			return err
		}
		item.Success = outcome == "success"
		return nil
	}, `SELECT a.kind, a.channel_id, a.model, a.outcome,
		COALESCE(json_extract(r.payload_json, '$.model'), ''), COALESCE(json_extract(r.payload_json, '$.channelName'), '')
		FROM request_logs r JOIN availability_samples a ON a.request_log_id=r.id
		WHERE r.request_id=? AND a.outcome<>'ignored' ORDER BY r.id`, requestID)
}
