package insights

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPromptText_OutputExamplesMatchTypes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		example any
	}{
		{
			name: "review",
			example: reviewBatchOutput{
				ReviewContent: ReviewContent{
					Overall:   "整体评价",
					Strengths: []string{},
					Items: []ReviewItem{{
						Turn:     1,
						Original: "本批用户原文",
						Problem:  "具体问题",
						Improved: "保持原意的改写",
						Reason:   "依据后续表现说明原因",
						Category: "goal",
						Severity: "medium",
					}},
				},
				ContextNote: "本批前情",
			},
		},
		{name: "review_merge", example: reviewOverview{Overall: "整体评价", Strengths: []string{"具体亮点"}}},
		{name: "review_audit", example: reviewAuditDecision{Keep: []int{0}}},
		{
			name: "summary",
			example: SummaryContent{
				Goal:     "协作目的",
				Progress: "实际进展",
				Stuck:    "",
				Mood:     "当时感受",
				Outcome:  "ongoing",
				Roasts: []SummaryQuote{{
					Quote: "对应轮次的用户原文",
					Turn:  1,
					Why:   "有依据的感受",
				}},
				Praises: []SummaryQuote{},
			},
		},
		{
			name: "chat",
			example: speech{
				Messages: []string{"要发的话"},
				Image:    &speechImage{Prompt: "中文画面描述", Caption: "配文"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt, err := promptText(tc.name)
			require.NoError(t, err)
			require.NotContains(t, prompt, "{{json_output}}")
			require.Equal(t, 1, strings.Count(prompt, jsonOutputContract))
			expected, err := json.Marshal(tc.example)
			require.NoError(t, err)
			lines := strings.Split(strings.TrimSpace(prompt), "\n")
			require.JSONEq(t, string(expected), lines[len(lines)-1])
		})
	}
}
