package logs

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// activeConversationWindow 「活跃会话」筛选的判定窗口：
// 正在发送中，或最近 30 分钟内有过请求的会话。
const activeConversationWindow = 30 * time.Minute

// GetBlockedLogs 分页查询拦截记录。
// registry 用于「活跃会话」筛选（activeOnly=true），可为 nil（不筛选）。
func GetBlockedLogs(store *sensitive.BlockedStore, registry *conversation.Registry) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "拦截记录存储未初始化"})
			return
		}
		options, ok := parseBlockedLogListOptions(c, registry)
		if !ok {
			return
		}

		groupKey := strings.TrimSpace(c.Query("groupKey"))
		groupBy := strings.TrimSpace(c.Query("groupBy"))
		if groupKey != "" && groupBy != "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "groupKey 与 groupBy 不能同时使用"})
			return
		}
		if groupKey != "" {
			result, err := store.ListGroupEntries(c.Request.Context(), options, groupKey)
			if err != nil {
				if errors.Is(err, sensitive.ErrInvalidBlockedLogGroupKey) {
					c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的会话分组标识"})
					return
				}
				c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取会话明细拦截记录失败"})
				return
			}
			c.JSON(http.StatusOK, result)
			return
		}
		if strings.EqualFold(groupBy, "conversation") {
			result, err := store.ListGrouped(c.Request.Context(), options)
			if err != nil {
				c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取会话分组拦截记录失败"})
				return
			}
			c.JSON(http.StatusOK, result)
			return
		}
		if groupBy != "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的分组方式"})
			return
		}
		result, err := store.List(c.Request.Context(), options)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取拦截记录失败"})
			return
		}
		c.JSON(http.StatusOK, result)
	})
}

// parseBlockedLogListOptions 解析并校验拦截记录列表的公共筛选参数。
// 校验失败时已写回响应，调用方直接 return。
func parseBlockedLogListOptions(c *common.Context, registry *conversation.Registry) (sensitive.BlockedLogListOptions, bool) {
	page, ok := parseBlockedLogPositiveInt(c, "page", 1, 0)
	if !ok {
		return sensitive.BlockedLogListOptions{}, false
	}
	pageSize, ok := parseBlockedLogPositiveInt(c, "pageSize", 20, 100)
	if !ok {
		return sensitive.BlockedLogListOptions{}, false
	}
	apiType := strings.ToLower(strings.TrimSpace(c.Query("apiType")))
	if apiType != "" && !sensitive.ValidBlockedLogAPIType(apiType) {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的 API 类型"})
		return sensitive.BlockedLogListOptions{}, false
	}
	blockType := strings.ToLower(strings.TrimSpace(c.Query("blockType")))
	if blockType != "" && !sensitive.ValidBlockType(blockType) {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的拦截类型"})
		return sensitive.BlockedLogListOptions{}, false
	}
	category := strings.ToLower(strings.TrimSpace(c.Query("category")))
	if category != "" && category != sensitive.BlockCategoryDangerousCmd {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的拦截类别"})
		return sensitive.BlockedLogListOptions{}, false
	}
	if category != "" && blockType != "" {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "拦截类型与类别不能同时筛选"})
		return sensitive.BlockedLogListOptions{}, false
	}
	from, to, ok := parseLogListRange(c)
	if !ok {
		return sensitive.BlockedLogListOptions{}, false
	}
	options := sensitive.BlockedLogListOptions{
		APIType: apiType, BlockType: blockType, Category: category, From: from, To: to, Page: page, PageSize: pageSize,
	}
	if activeOnly := strings.TrimSpace(c.Query("activeOnly")); activeOnly != "" && activeOnly != "false" {
		if activeOnly != "true" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的 activeOnly 参数"})
			return sensitive.BlockedLogListOptions{}, false
		}
		// 活跃会话为空时传入空切片，store 侧按"匹配不到任何记录"处理。
		if registry == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "对话记录未初始化"})
			return sensitive.BlockedLogListOptions{}, false
		}
		ids, err := registry.ActiveIDs(c.Request.Context(), time.Now().Add(-activeConversationWindow))
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "查询活跃会话失败"})
			return sensitive.BlockedLogListOptions{}, false
		}
		if ids == nil {
			ids = []string{}
		}
		options.Conversations = ids
	}
	return options, true
}

// GetBlockedLog 获取单条拦截记录。
func GetBlockedLog(store *sensitive.BlockedStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "拦截记录存储未初始化"})
			return
		}
		entry, found, err := store.Get(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取拦截记录失败"})
			return
		}
		if !found {
			c.JSON(http.StatusNotFound, map[string]any{"error": "拦截记录不存在"})
			return
		}
		c.JSON(http.StatusOK, entry)
	})
}

// parseMaskRefs 统一解析单条记录中的单引用或换行分隔多引用并保序去重。
func parseMaskRefs(raw string) ([]string, bool) {
	var refs []string
	seen := make(map[string]struct{})
	for part := range strings.SplitSeq(raw, "\n") {
		ref := strings.TrimSpace(part)
		if ref == "" {
			continue
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		if len(refs) == sensitive.MaxAuditRefsPerEvent {
			return refs, true
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}
	return refs, false
}

// RevealBlockedLogSecrets 仅查询本次命中关联的本地映射或拦截原文加密表，片段中的其他占位符不参与还原。
// 旧摘要可能含原值。查看接口只按关联引用解密，引用存在也可能已被清理。
func RevealBlockedLogSecrets(store *sensitive.BlockedStore, mappings *sensitive.MappingStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil || mappings == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "脱敏映射未初始化"})
			return
		}
		ctx := c.Request.Context()
		entry, found, err := store.Get(ctx, id)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return
			}
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取拦截记录失败"})
			return
		}
		if !found {
			c.JSON(http.StatusNotFound, map[string]any{"error": "拦截记录不存在"})
			return
		}
		common.NoStore(c)
		secrets := make([]map[string]any, 0, 1)
		refs, overflow := parseMaskRefs(entry.MaskRef)
		truncated := entry.MaskRefTruncated || overflow
		if entry.CanReveal {
			for _, ref := range refs {
				lookup, err := mappings.LookupRevealRefContext(ctx, ref)
				if err != nil {
					if errors.Is(err, context.Canceled) || ctx.Err() != nil {
						return
					}
					c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取脱敏映射失败"})
					return
				}
				item := map[string]any{"placeholder": ref, "found": lookup.Found, "kind": sensitive.RevealRefKind(ref)}
				if lookup.Found {
					item["original"] = lookup.Original
				}
				secrets = append(secrets, item)
			}
		}
		c.JSON(http.StatusOK, map[string]any{"secrets": secrets, "maskRefTruncated": truncated})
	})
}

// AddBlockedLogAllowlist 从拦截/脱敏明细页一键将指定原文或通配模式加入内容安全放行列表。
// 默认按精确字面量保存；列表关闭时，需确认开启整表或选择仅保存。
// 响应不回显原文，只返回条目新增、开关变化与当前生效状态。
func AddBlockedLogAllowlist(cfgManager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if cfgManager == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "配置管理器未初始化"})
			return
		}
		var req struct {
			Entry                         string `json:"entry"`
			Mode                          string `json:"mode"`
			SaveOnly                      bool   `json:"saveOnly"`
			ConfirmEnable                 bool   `json:"confirmEnable"`
			ExpectedContentSafetyRevision string `json:"expectedContentSafetyRevision"`
		}
		if !common.BindJSONOrError(c, &req, "无效的放行条目参数") {
			return
		}
		result, err := cfgManager.AddContentSafetyAllowlistEntry(req.Entry, config.AllowlistAddOptions{
			Mode:                          config.AllowlistRuleMode(strings.TrimSpace(req.Mode)),
			EnableAllowlist:               !req.SaveOnly,
			RequireConfirmation:           !req.ConfirmEnable || req.ExpectedContentSafetyRevision == "",
			ExpectedContentSafetyRevision: req.ExpectedContentSafetyRevision,
		})
		if errors.Is(err, config.ErrAllowlistEnableConfirm) {
			c.JSON(http.StatusConflict, map[string]any{
				"error":                 config.ErrAllowlistEnableConfirm.Error(),
				"code":                  "ALLOWLIST_ENABLE_CONFIRM",
				"reenabledEntryCount":   result.ReenabledEntryCount,
				"contentSafetyRevision": result.ConfirmationRevision,
			})
			return
		}
		if err != nil {
			common.WriteSaveError(c, "添加到放行列表失败", err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
}

// DeleteBlockedLog 删除单条拦截记录。
func DeleteBlockedLog(store *sensitive.BlockedStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "拦截记录存储未初始化"})
			return
		}
		deleted, err := store.Delete(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "删除拦截记录失败"})
			return
		}
		if !deleted {
			c.JSON(http.StatusNotFound, map[string]any{"error": "拦截记录不存在"})
			return
		}
		c.Status(http.StatusNoContent)
	})
}

// ClearBlockedLogs 清空全部拦截记录。
func ClearBlockedLogs(store *sensitive.BlockedStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "拦截记录存储未初始化"})
			return
		}
		deleted, err := store.Clear(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "清空拦截记录失败"})
			return
		}
		c.JSON(http.StatusOK, map[string]any{"success": true, "deleted": deleted})
	})
}

func parseBlockedLogPositiveInt(c *common.Context, name string, defaultValue, maximum int) (int, bool) {
	value, ok := positiveLogInt(strings.TrimSpace(c.Query(name)), defaultValue, maximum)
	if !ok {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的分页参数 " + name})
	}
	return value, ok
}

func parseBlockedLogID(c *common.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的拦截记录 ID"})
		return 0, false
	}
	return id, true
}
