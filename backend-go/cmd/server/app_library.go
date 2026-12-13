package main

import (
	"context"
	"fmt"
	adminai "insistanan/api-proxy/internal/api/admin/ai"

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
	a.localModels = localembed.New(root)
	a.registerWorker("本地向量模型", a.localModels.Close)
	a.library, err = adminai.New(a.aiCaller, a.localModels, a.searchDocuments)
	if err != nil {
		return err
	}
	a.registerWorker("检索索引", a.library.Close)
	a.skillsAPI.OnChange = func() { a.library.Changed("Skills") }
	a.registerWorker("Skills 定期补齐与收集", a.skillsAPI.StartMaintenance(a.cfgManager.GetScheduleSettings))
	return nil
}
func (a *app) searchDocuments(ctx context.Context, scope string) ([]aisearch.Item, error) {
	var out []aisearch.Item
	switch scope {
	case "Skills":
		list, err := a.skillsAPI.Catalog()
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
			out = append(out, aisearch.Item{ID: v.LocationKey + ":" + v.Name, Title: v.Name, Tags: []string{v.DisplayName, v.TranslatedName, v.Description, v.TranslatedDescription, v.Note}, Group: v.Group, Content: strings.ReplaceAll(v.SearchContent, "\r\n", "\n")})
		}
	case "提示词":
		if a.promptLibrary == nil {
			return nil, fmt.Errorf("提示词库不可用")
		}
		entries, err := a.promptLibrary.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, v := range entries {
			out = append(out, aisearch.Item{ID: v.ID, Title: v.Title, Tags: v.Tags, Content: v.Content})
		}
	case "备忘录":
		if a.memoStore == nil {
			return nil, fmt.Errorf("备忘录不可用")
		}
		entries, err := a.memoStore.List(ctx)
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
