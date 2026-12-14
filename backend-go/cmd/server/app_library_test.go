package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/skills"
)

func TestSkillSearchItem_UsesSummaryInsteadOfFullBody(t *testing.T) {
	item := skillSearchItem(skills.Item{
		LocationKey:           "project",
		Name:                  "generate-image",
		DisplayName:           "生图与风格蒸馏",
		TranslatedName:        "生图与风格蒸馏",
		Description:           "Generate and edit images.",
		TranslatedDescription: "一站式生图、改图与风格提取。",
		Note:                  "内置常用",
		Group:                 "多媒体",
		SearchContent:         "---\nname: generate-image\ndescription: Generate and edit images.\n---\n\n正文里的无关关键词：不用于视频剪辑、数据库迁移或运维部署。",
	})
	require.Equal(t, "project:generate-image", item.ID)
	require.Equal(t, "generate-image", item.Title)
	require.Equal(t, []string{"生图与风格蒸馏", "内置常用"}, item.Tags)
	require.Equal(t, "多媒体", item.Group)
	require.Contains(t, item.Content, "Generate and edit images.")
	require.Contains(t, item.Content, "一站式生图、改图与风格提取。")
	require.NotContains(t, item.Content, "数据库迁移")
}

func TestSkillSearchItem_FallsBackToTrimmedBodyWithoutDescription(t *testing.T) {
	item := skillSearchItem(skills.Item{
		LocationKey:   "project",
		Name:          "custom-tool",
		SearchContent: "---\nname: custom-tool\n---\n\n# 自定义工具\n\n用于批量处理音频素材。",
	})
	require.Equal(t, "# 自定义工具 用于批量处理音频素材。", item.Content)
	require.NotContains(t, item.Content, "name: custom-tool")
}
