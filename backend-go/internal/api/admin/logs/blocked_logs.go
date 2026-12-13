package logs

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/safety/sensitive"
)

var blockedLogPlaceholderPattern = regexp.MustCompile(`MASKED_[A-Z0-9_]+_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)`)

// activeConversationWindow 「活跃会话」筛选的判定窗口：
// 正在发送中，或最近 30 分钟内有过请求的会话。
const activeConversationWindow = 30 * time.Minute

// GetBlockedLogs 分页查询拦截记录。
// registry 用于「活跃会话」筛选（activeOnly=true），可为 nil（不筛选）。
func GetBlockedLogs(store *sensitive.BlockedStore, registry *conversation.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "拦截记录存储未初始化"})
			return
		}
		options, ok := parseBlockedLogListOptions(c, registry)
		if !ok {
			return
		}

		groupKey := strings.TrimSpace(c.Query("groupKey"))
		groupBy := strings.TrimSpace(c.Query("groupBy"))
		if groupKey != "" && groupBy != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "groupKey 与 groupBy 不能同时使用"})
			return
		}
		if groupKey != "" {
			result, err := store.ListGroupEntries(c.Request.Context(), options, groupKey)
			if err != nil {
				if errors.Is(err, sensitive.ErrInvalidBlockedLogGroupKey) {
					c.JSON(http.StatusBadRequest, gin.H{"error": "无效的会话分组标识"})
					return
				}
				c.JSON(http.StatusInternalServerError, gin.H{"error": "读取会话明细拦截记录失败"})
				return
			}
			c.JSON(http.StatusOK, result)
			return
		}
		if strings.EqualFold(groupBy, "conversation") {
			result, err := store.ListGrouped(c.Request.Context(), options)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "读取会话分组拦截记录失败"})
				return
			}
			c.JSON(http.StatusOK, result)
			return
		}
		if groupBy != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的分组方式"})
			return
		}
		result, err := store.List(c.Request.Context(), options)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取拦截记录失败"})
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// parseBlockedLogListOptions 解析并校验拦截记录列表的公共筛选参数。
// 校验失败时已写回响应，调用方直接 return。
func parseBlockedLogListOptions(c *gin.Context, registry *conversation.Registry) (sensitive.BlockedLogListOptions, bool) {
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
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 API 类型"})
		return sensitive.BlockedLogListOptions{}, false
	}
	blockType := strings.ToLower(strings.TrimSpace(c.Query("blockType")))
	if blockType != "" && !sensitive.ValidBlockType(blockType) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的拦截类型"})
		return sensitive.BlockedLogListOptions{}, false
	}
	category := strings.ToLower(strings.TrimSpace(c.Query("category")))
	if category != "" && category != sensitive.BlockCategoryDangerousCmd {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的拦截类别"})
		return sensitive.BlockedLogListOptions{}, false
	}
	if category != "" && blockType != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "拦截类型与类别不能同时筛选"})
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
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 activeOnly 参数"})
			return sensitive.BlockedLogListOptions{}, false
		}
		// 活跃会话为空时传入空切片，store 侧按"匹配不到任何记录"处理。
		if registry == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "对话记录未初始化"})
			return sensitive.BlockedLogListOptions{}, false
		}
		ids, err := registry.ActiveIDs(c.Request.Context(), time.Now().Add(-activeConversationWindow))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询活跃会话失败"})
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
func GetBlockedLog(store *sensitive.BlockedStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "拦截记录存储未初始化"})
			return
		}
		entry, found, err := store.Get(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取拦截记录失败"})
			return
		}
		if !found {
			c.JSON(http.StatusNotFound, gin.H{"error": "拦截记录不存在"})
			return
		}
		c.JSON(http.StatusOK, entry)
	}
}

// RevealBlockedLogSecrets 按拦截记录中的脱敏占位符还原原文。
// 拦截记录本身不保存密钥，只能查仍在本地映射库中的占位符。
func RevealBlockedLogSecrets(store *sensitive.BlockedStore, mappings *sensitive.MappingStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil || mappings == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "密钥还原未初始化"})
			return
		}
		entry, found, err := store.Get(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取拦截记录失败"})
			return
		}
		if !found {
			c.JSON(http.StatusNotFound, gin.H{"error": "拦截记录不存在"})
			return
		}
		placeholders := blockedLogPlaceholderPattern.FindAllString(entry.PromptSnippet, -1)
		seen := make(map[string]struct{}, len(placeholders))
		secrets := make([]gin.H, 0, len(placeholders))
		for _, placeholder := range placeholders {
			if _, exists := seen[placeholder]; exists {
				continue
			}
			seen[placeholder] = struct{}{}
			lookup, err := mappings.LookupPlaceholder(placeholder)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "读取脱敏映射失败"})
				return
			}
			item := gin.H{"placeholder": placeholder, "found": lookup.Found}
			if lookup.Found {
				item["original"] = lookup.Original
			}
			secrets = append(secrets, item)
		}
		c.JSON(http.StatusOK, gin.H{"secrets": secrets})
	}
}

// DeleteBlockedLog 删除单条拦截记录。
func DeleteBlockedLog(store *sensitive.BlockedStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseBlockedLogID(c)
		if !ok {
			return
		}
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "拦截记录存储未初始化"})
			return
		}
		deleted, err := store.Delete(c.Request.Context(), id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "删除拦截记录失败"})
			return
		}
		if !deleted {
			c.JSON(http.StatusNotFound, gin.H{"error": "拦截记录不存在"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// ClearBlockedLogs 清空全部拦截记录。
func ClearBlockedLogs(store *sensitive.BlockedStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "拦截记录存储未初始化"})
			return
		}
		deleted, err := store.Clear(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "清空拦截记录失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "deleted": deleted})
	}
}

func parseBlockedLogPositiveInt(c *gin.Context, name string, defaultValue, maximum int) (int, bool) {
	value, ok := positiveLogInt(strings.TrimSpace(c.Query(name)), defaultValue, maximum)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的分页参数 " + name})
	}
	return value, ok
}

func parseBlockedLogID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的拦截记录 ID"})
		return 0, false
	}
	return id, true
}
