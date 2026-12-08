package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/insights"
)

// 仅适配阅读器的统一消息；客户端格式、分支和正文完整性由 history 维护。
func (s insightsLogSource) ReadLocal(ctx context.Context, revisions map[string]string, visit func(insights.LocalSession) error) error {
	if s.history == nil {
		return fmt.Errorf("本地历史阅读器未初始化")
	}
	listing, err := s.history.List(ctx, "")
	if err != nil {
		return err
	}
	var errs []error
	for _, source := range listing.Sources {
		if source.ErrorCount > 0 {
			errs = append(errs, fmt.Errorf("%s 历史扫描失败: %v", source.Agent, source.Errors))
		}
	}
	for _, item := range listing.Sessions {
		if item.Subagent || revisions[item.Key] == insights.LocalAnalysisComplete {
			continue
		}
		if item.Updated > time.Now().Add(-3*time.Hour).UnixMilli() {
			if err := visit(insights.LocalSession{Key: item.Key, Updated: item.Updated, Deferred: true}); err != nil {
				return err
			}
			continue
		}
		snapshot, err := s.history.ReadSnapshot(ctx, item.Key, revisions[item.Key])
		if errors.Is(err, history.ErrSessionTooLarge) || errors.Is(err, history.ErrSessionChanged) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("读取 %s 会话 %s 失败: %w", item.Agent, item.ID, err))
			continue
		}
		if snapshot.Revision == revisions[item.Key] {
			continue
		}
		local := localInsightSession(snapshot)
		if err := visit(local); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func localInsightSession(snapshot history.Snapshot) insights.LocalSession {
	item := snapshot.Session
	result := insights.LocalSession{Key: item.Key, Revision: snapshot.Revision, ID: item.ID, Client: item.Agent, Title: item.Title, Updated: item.Updated, Notices: snapshot.Notices}
	messages := make([]insights.Message, 0, len(snapshot.Messages))
	counts := map[string]int{}
	for _, original := range snapshot.Messages {
		message := insights.Message{Role: original.Role, Model: original.Model, At: original.Time}
		if original.Role == "assistant" && original.Model != "" && !strings.HasPrefix(original.Model, "<") {
			counts[original.Model]++
		}
		for _, block := range original.Blocks {
			message.Blocks = append(message.Blocks, insights.Block{Kind: block.Kind, Text: block.Text, Name: block.Name, CallID: block.CallID, Error: block.Error})
		}
		messages = append(messages, message)
	}
	for model := range counts {
		result.Models = append(result.Models, model)
	}
	sort.Slice(result.Models, func(i, j int) bool {
		if counts[result.Models[i]] != counts[result.Models[j]] {
			return counts[result.Models[i]] > counts[result.Models[j]]
		}
		return result.Models[i] < result.Models[j]
	})
	result.Transcript = insights.BuildTranscript(messages)
	return result
}
