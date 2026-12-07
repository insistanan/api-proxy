package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/storage/logger"
)

type insightsLogSource struct {
	logs    *logger.Store
	history *history.Service
}

func (s insightsLogSource) ReadReply(ctx context.Context, requestID string) (string, error) {
	entry, err := s.logs.QueryExtractReply(ctx, requestID)
	if err != nil || entry == nil {
		return "", err
	}
	if entry.Truncated {
		log.Printf("[Insights-补全] 跳过被截断的末轮回复: request=%s phase=%s", requestID, entry.Phase)
		return "", nil
	}
	text, err := insightsReplyText(ctx, *entry)
	if err != nil {
		return "", fmt.Errorf("读取请求 %s 的 %s 回复失败: %w", requestID, entry.Phase, err)
	}
	return text, nil
}

func (s insightsLogSource) ReadBatch(ctx context.Context, cursor insights.ExtractCursor, now time.Time) (insights.ExtractBatch, error) {
	batch := insights.ExtractBatch{Next: cursor, Requests: []insights.ExtractedRequest{}}
	rows, err := s.logs.QueryExtractRequests(ctx, cursor.StartedAt, cursor.RequestID, 200)
	if err != nil {
		return batch, err
	}
	for _, row := range rows {
		summary := row.Summary
		if !slices.Contains(summary.Phases, logger.PhaseRequestEnd) && now.UnixMilli()-row.StartedAt < (30*time.Minute).Milliseconds() {
			break
		}
		if summary.CompactionKind != "" {
			batch.Next = insights.ExtractCursor{StartedAt: row.StartedAt, RequestID: summary.RequestID}
			continue
		}
		request, err := s.readRequest(ctx, row)
		if err != nil {
			return batch, fmt.Errorf("读取请求 %s 素材失败: %w", summary.RequestID, err)
		}
		batch.Requests = append(batch.Requests, request)
		batch.Next = insights.ExtractCursor{StartedAt: row.StartedAt, RequestID: summary.RequestID}
	}
	return batch, nil
}

func (s insightsLogSource) readRequest(ctx context.Context, row logger.ExtractLogRequest) (insights.ExtractedRequest, error) {
	summary := row.Summary
	request := insights.ExtractedRequest{
		RequestID: summary.RequestID, SessionKey: row.Key, APIType: summary.APIType,
		ConversationID: summary.ConversationID, ClientFamily: summary.ClientFamily,
		Title: row.Title, AgentID: summary.AgentID, StartedAt: row.StartedAt,
	}
	if request.AgentID == "" {
		input, err := s.logs.QueryExtractInput(ctx, request.RequestID)
		if err != nil {
			return request, err
		}
		if input == nil {
			request.IncompleteReason = "日志正文未采集或已过期"
		} else {
			messages, err := insights.NormalizeTranscript(request.APIType, []byte(input.Body))
			if err != nil {
				if input.Truncated {
					request.Truncated = true
					request.IncompleteReason = "日志正文被截断，部分轮次缺失"
				} else {
					return request, err
				}
			} else {
				request.Transcript = insights.BuildTranscript(messages)
				request.Truncated = input.Truncated
				if summary.Context != nil && summary.Context.Completeness != "captured" {
					request.Truncated = true
				}
			}
		}
	}
	models, err := s.logs.QueryExtractModels(ctx, request.RequestID)
	if err != nil {
		return request, err
	}
	for _, model := range models {
		if strings.TrimSpace(model.ResolvedModel) == "" || model.ChannelID == "" {
			log.Printf("[Insights] 跳过缺少模型或渠道 ID 的观测记录: request=%s", request.RequestID)
			continue
		}
		request.Models = append(request.Models, insights.ModelObservation{
			Kind: model.Kind, ChannelID: model.ChannelID, ChannelName: model.ChannelName,
			ResolvedModel: model.ResolvedModel, RequestedModel: model.RequestedModel, Success: model.Success,
		})
	}
	return request, nil
}
