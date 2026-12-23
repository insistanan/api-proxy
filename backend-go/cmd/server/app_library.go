package main

import (
	"context"
	"fmt"
	adminai "insistanan/api-proxy/internal/api/admin/ai"
	"insistanan/api-proxy/internal/clients/skills"

	"insistanan/api-proxy/internal/management/aisearch"
	"insistanan/api-proxy/internal/management/localembed"
	"path/filepath"
	"strings"
)

func (a *app) initLibrary() error {
	root, err := filepath.Abs(".config/models/embeddings")
	if err != nil {
		return err
	}
	a.management.localModels = localembed.New(root)
	a.registerWorker("本地向量模型", a.management.localModels.Close)
	a.management.library, err = adminai.New(a.safety.aiCaller, a.management.localModels, a.searchDocuments)
	if err != nil {
		return err
	}
	a.registerWorker("检索索引", a.management.library.Close)
	a.clients.skillsAPI.OnChange = func() { a.management.library.Changed("Skills") }
	a.registerWorker("Skills 定期补齐与收集", a.clients.skillsAPI.StartMaintenance(a.infra.cfgManager.GetScheduleSettings))
	return nil
}
func (a *app) searchDocuments(ctx context.Context, scope string) ([]aisearch.Item, error) {
	var out []aisearch.Item
	switch scope {
	case "Skills":
		list, err := a.clients.skillsAPI.Catalog()
		if err != nil {
			return nil, err
		}

		for _, loc := range list.Locations {
			if loc.Error != "" {
				return nil, fmt.Errorf("读取 %s 失败: %s", loc.Agent, loc.Error)
			}
		}
		for _, v := range list.Skills {
			if !v.Valid {
				continue
			}
			out = append(out, skillSearchItem(v))
		}
	case "提示词":
		if a.management.promptLibrary == nil {
			return nil, fmt.Errorf("提示词库不可用")
		}
		entries, err := a.management.promptLibrary.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, v := range entries {
			out = append(out, aisearch.Item{ID: v.ID, Title: v.Title, Tags: v.Tags, Content: v.Content})
		}
	case "备忘录":
		if a.management.memoStore == nil {
			return nil, fmt.Errorf("备忘录不可用")
		}
		entries, err := a.management.memoStore.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, v := range entries {
			tags := []string{v.Kind, v.Status}
			if v.Kind == "todo" {
				tags = append(tags, "待办")
			} else {
				tags = append(tags, "文本")
			}
			for _, file := range v.Attachments {
				tags = append(tags, file.Name)
			}
			out = append(out, aisearch.Item{ID: v.ID, Title: v.Title, Category: v.Category, Tags: tags, Content: strings.TrimSpace(v.Content)})
		}
	default:
		return nil, fmt.Errorf("未知搜索范围")
	}
	return out, nil
}

// Skills 索引只提取名称、译名、摘要与备注，避免把整篇 SKILL.md 正文里的示例和规则词灌进检索。
func skillSearchItem(v skills.Item) aisearch.Item {
	tags := uniqueSearchValues(v.Name, v.DisplayName, v.TranslatedName, v.Note)
	summary := uniqueSearchValues("", v.Description, v.TranslatedDescription)
	content := strings.Join(summary, "\n")
	if content == "" {
		content = skillFallbackSummary(v.SearchContent, 240)
	}
	return aisearch.Item{
		ID:      v.LocationKey + ":" + v.Name,
		Title:   v.Name,
		Tags:    tags,
		Group:   v.Group,
		Content: content,
	}
}

func uniqueSearchValues(skip string, values ...string) []string {
	var out []string
	seen := map[string]bool{}
	if s := strings.ToLower(strings.TrimSpace(skip)); s != "" {
		seen[s] = true
	}
	for _, value := range values {
		clean := strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

func skillFallbackSummary(raw string, maxRunes int) string {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			text = strings.TrimSpace(text[4+end+4:])
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return text
}
