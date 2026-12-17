package sensitive

import (
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
)

func normalizeBlockedLog(entry BlockedLog) (BlockedLog, error) {
	entry.APIType = strings.ToLower(strings.TrimSpace(entry.APIType))
	entry.BlockType = strings.ToLower(strings.TrimSpace(entry.BlockType))
	entry.RuleName = strings.TrimSpace(entry.RuleName)
	entry.PromptSnippet = truncatePromptSnippet(RedactAuditText(strings.TrimSpace(entry.PromptSnippet)))
	entry.Command = truncateAuditText(RedactAuditText(strings.TrimSpace(entry.Command)), 4096)
	if entry.AIReview != nil {
		review := *entry.AIReview
		review.Reason = truncateAuditText(RedactAuditText(review.Reason), 1024)
		entry.AIReview = &review
	}
	entry.ChannelName = strings.TrimSpace(entry.ChannelName)
	entry.Model = strings.TrimSpace(entry.Model)
	entry.RequestID = strings.TrimSpace(entry.RequestID)
	entry.ConversationID = strings.TrimSpace(entry.ConversationID)
	entry.ConfigMode = strings.ToLower(strings.TrimSpace(entry.ConfigMode))
	entry.Stage = strings.ToLower(strings.TrimSpace(entry.Stage))
	entry.ActualAction = strings.ToLower(strings.TrimSpace(entry.ActualAction))
	entry.MaskRefKind = strings.ToLower(strings.TrimSpace(entry.MaskRefKind))
	if !ValidBlockedLogAPIType(entry.APIType) {
		return BlockedLog{}, fmt.Errorf("不支持的 API 类型 %q", entry.APIType)
	}
	if !validBlockType(entry.BlockType) {
		return BlockedLog{}, fmt.Errorf("不支持的拦截类型 %q", entry.BlockType)
	}
	for label, value := range map[string]string{
		"规则名": entry.RuleName, "渠道名": entry.ChannelName, "模型": entry.Model,
		"请求 ID": entry.RequestID, "会话 ID": entry.ConversationID,
	} {
		if len([]rune(value)) > 256 {
			return BlockedLog{}, fmt.Errorf("%s不能超过 256 个字符", label)
		}
	}
	if err := validateBlockedLogDisposition(entry); err != nil {
		return BlockedLog{}, err
	}
	return entry, nil
}

// validateBlockedLogDisposition 校验配置模式、阶段与实际动作的取值范围；
// 空值表示旧记录或未提供，保持可读但不再据此推断。
func validateBlockedLogDisposition(entry BlockedLog) error {
	switch entry.ConfigMode {
	case "", config.ContentSafetyModeBlock, config.ContentSafetyModeMask, config.ContentSafetyModeAudit:
	default:
		return fmt.Errorf("不支持的配置模式 %q", entry.ConfigMode)
	}
	switch entry.Stage {
	case "", BlockedLogStageRequest, BlockedLogStageResponse:
	default:
		return fmt.Errorf("不支持的发生阶段 %q", entry.Stage)
	}
	switch entry.ActualAction {
	case "", BlockedLogActionBlocked, BlockedLogActionMasked, BlockedLogActionAudited, BlockedLogActionAllowed, BlockedLogActionUnmodified:
	default:
		return fmt.Errorf("不支持的拦截动作 %q", entry.ActualAction)
	}
	switch entry.MaskRefKind {
	case "", MaskRefKindMask, MaskRefKindAudit:
	default:
		return fmt.Errorf("不支持的引用类型 %q", entry.MaskRefKind)
	}
	return nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func normalizeBlockedLogListOptions(options BlockedLogListOptions) (BlockedLogListOptions, error) {
	options.APIType = strings.ToLower(strings.TrimSpace(options.APIType))
	options.BlockType = strings.ToLower(strings.TrimSpace(options.BlockType))
	options.Category = strings.ToLower(strings.TrimSpace(options.Category))
	if options.APIType != "" && !ValidBlockedLogAPIType(options.APIType) {
		return BlockedLogListOptions{}, fmt.Errorf("不支持的 API 类型 %q", options.APIType)
	}
	if options.BlockType != "" && !validBlockType(options.BlockType) {
		return BlockedLogListOptions{}, fmt.Errorf("不支持的拦截类型 %q", options.BlockType)
	}
	if options.Category != "" {
		if _, ok := blockCategoryTypes[options.Category]; !ok {
			return BlockedLogListOptions{}, fmt.Errorf("不支持的拦截类别 %q", options.Category)
		}
		if options.BlockType != "" {
			return BlockedLogListOptions{}, fmt.Errorf("拦截类型与类别不能同时筛选")
		}
	}
	if options.Page == 0 {
		options.Page = 1
	}
	if options.Page < 1 {
		return BlockedLogListOptions{}, fmt.Errorf("页码必须大于 0")
	}
	if options.PageSize == 0 {
		options.PageSize = defaultBlockedLogPageSize
	}
	if options.PageSize < 1 || options.PageSize > maxBlockedLogPageSize {
		return BlockedLogListOptions{}, fmt.Errorf("每页数量必须在 1 到 %d 之间", maxBlockedLogPageSize)
	}
	if !options.From.IsZero() {
		options.From = options.From.UTC()
	}
	if !options.To.IsZero() {
		options.To = options.To.UTC()
	}
	if !options.From.IsZero() && !options.To.IsZero() && options.From.After(options.To) {
		return BlockedLogListOptions{}, fmt.Errorf("开始时间不能晚于结束时间")
	}
	return options, nil
}

func truncatePromptSnippet(value string) string {
	return truncateAuditText(value, maxPromptSnippetRunes)
}

func truncateAuditText(value string, limit int) string {
	return utils.TruncateRunes(value, limit)
}

// ValidBlockedLogAPIType 校验拦截记录支持的来源协议。
func ValidBlockedLogAPIType(value string) bool {
	switch value {
	case "messages", "responses", "chat", "gemini", "images":
		return true
	default:
		return false
	}
}

// ValidBlockType 校验拦截类型的完整枚举（写入与筛选共用，保持两侧一致）。
func ValidBlockType(value string) bool {
	return validBlockType(value)
}

func validBlockType(value string) bool {
	switch value {
	case BlockTypeSensitiveWord, BlockTypeSensitiveInfo, BlockTypeCredential, BlockTypeDangerousCmd, BlockTypeWhitelist,
		BlockTypeDangerousCmdAI, BlockTypeDangerousCmdAllow, BlockTypeSemanticObserve, BlockTypeAllowlist, BlockTypeCustomRule, BlockTypeRestoreMiss:
		return true
	default:
		return false
	}
}
