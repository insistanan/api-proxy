package proxycore

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
)

const compactionRequestKey = "__compaction_request"
const compactionSourceTargetKey = "__compaction_source_target"

type compactionSourceTarget struct {
	channelID string
	model     string
}

// BindCompactionRequest 同时供普通入口与独立 compact 端点使用。
func BindCompactionRequest(c *gin.Context, kind string, body []byte) (contract.CompactionRequest, error) {
	r, err := contract.DetectCompaction(kind, c.Request.URL.Path, body)
	if err != nil {
		return r, err
	}
	c.Set(compactionRequestKey, r)
	if r.Kind != "" {
		c.Header("X-Api-Proxy-Compaction", r.Kind)
		log.Printf("[Compaction] requestId=%s kind=%s evidence=%s", RequestLogID(c), r.Kind, r.Evidence)
		if state := requestLifecycle(c); state != nil {
			state.CompactionKind, state.CompactionEvidence = r.Kind, r.Evidence
		}
	}
	return r, nil
}

func compactionRequest(c *gin.Context) contract.CompactionRequest {
	if c == nil {
		return contract.CompactionRequest{}
	}
	value, _ := c.Get(compactionRequestKey)
	r, _ := value.(contract.CompactionRequest)
	return r
}

// ResolveCompactionSource 只读取已有会话路由；压缩不能重新分类、建立会话或改写亲和。
func ResolveCompactionSource(c *gin.Context, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, kind scheduler.ChannelKind, body []byte, model, conversationID string) (*config.UpstreamConfig, int, error) {
	index, explicit, err := ExtractRequestedChannelIndex(body)
	if err != nil {
		return nil, 0, err
	}
	if conversationID != "" && sch.GetConversationRegistry() != nil {
		record, err := sch.GetConversationRegistry().Lookup(c.Request.Context(), conversationID)
		if err != nil {
			return nil, 0, err
		}
		if record != nil {
			source := record.LastDelivered
			pinned, id, name := -1, "", ""
			if source.Kind != "" {
				if source.Kind != string(kind) || source.Model == "" {
					return nil, 0, fmt.Errorf("主会话已交付的协议或模型与压缩请求不兼容")
				}
				pinned, id, name = source.ChannelIndex, source.ChannelID, source.ChannelName
			} else if record.LastResolved != nil && compactionRequest(c).Kind != "automatic" {
				return nil, 0, fmt.Errorf("主会话缺少已交付来源，请先完成一次普通请求后再压缩")
			}
			if override := record.RouteOverride; override != nil {
				if override.Kind != string(kind) {
					return nil, 0, fmt.Errorf("压缩请求与会话固定协议不一致")
				}
				pinned, id = override.ChannelIndex, override.ChannelID
			}
			if id != "" {
				channels, _, err := cfg.GetChannelConfig(string(kind))
				if err != nil {
					return nil, 0, err
				}
				pinned = -1
				for i := range channels {
					if channels[i].ID == id {
						pinned = i
						break
					}
				}
				if pinned < 0 {
					return nil, 0, fmt.Errorf("主会话渠道已不存在，拒绝重新选择压缩来源")
				}
			}
			if pinned >= 0 {
				if explicit && pinned != index {
					return nil, 0, fmt.Errorf("压缩请求不能覆盖主会话渠道")
				}
				up, resolved, err := ResolveRequestedUpstream(cfg, kind, pinned)
				if err != nil {
					return nil, 0, err
				}
				if id != "" && up.ID != id {
					return nil, 0, fmt.Errorf("主会话渠道配置已变化，请先恢复主会话路由")
				}
				if source.Kind != "" {
					sameChannel := source.ChannelID == up.ID
					if source.ChannelID == "" {
						sameChannel = source.ChannelIndex == resolved && (name == "" || name == up.Name)
					}
					if !sameChannel {
						return nil, 0, fmt.Errorf("主会话固定渠道与实际模型来源不一致，拒绝重新选择压缩来源")
					}
					// 选渠许可会重新读取配置，实际模型随请求保存，不能被映射首项覆盖。
					c.Set(compactionSourceTargetKey, compactionSourceTarget{channelID: up.ID, model: source.Model})
				}
				return up, resolved, nil
			}
		}
	}
	if explicit {
		return ResolveRequestedUpstream(cfg, kind, index)
	}
	return cfg.GetCurrentUpstreamWithIndexForModelForKind(string(kind), model)
}

// 独立原生压缩复用已有会话及来源渠道，不增加对话轮次。
func runIndependentCompactionRequest(c *gin.Context, env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, spec ProtocolSpec, body []byte, model string, stream bool, start time.Time) {
	identity := ResolveConversationIdentity(c, body)
	conversationID, err := ResolveExistingConversationID(c.Request.Context(), sch, spec.Kind, identity)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "CONVERSATION_STORE_ERROR"})
		return
	}
	pipeline.AttachHookPipeline(c, spec.HookPipeline, pipeline.HookContext{
		RedactionScope: RedactionScope(identity, env.Current().ProxyAccessKey), APIType: string(spec.Kind),
		Model: model, Stream: stream, RequestID: RequestLogID(c), ConversationID: conversationID,
	})
	defer pipeline.ClearAttachedSensitiveData(c)
	if err := pipeline.AssignAttachedConversation(c.Request.Context(), c, conversationID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "CONTENT_SAFETY_LOG_ERROR"})
		return
	}
	if err := pipeline.RunAttachedPreRequestHooks(c.Request.Context(), c, c.Request, "", string(spec.Kind)); err != nil {
		handleContentSafetyPreparationError(c, spec.LogName, err)
		return
	}
	if prepared, ok := pipeline.PreparedRequestBody(c.Request); ok {
		body = prepared
	}
	RestoreRequestBody(c, body)
	if state := requestLifecycle(c); state != nil {
		state.Model, state.Stream, state.ConversationID = model, stream, conversationID
		recordRequestLifecycle(c, env, spec.LogName, logger.PhaseRequestStart, state)
	}
	LogOriginalRequest(c, body, env, spec.LogName)
	owner, _, err := ResolveCompactionSource(c, cfg, sch, spec.Kind, body, model, conversationID)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "COMPACTION_SOURCE_UNAVAILABLE"})
		return
	}
	c.Set(upstreamreq.ContextKeyConversationUserID, conversationID)
	selection, err := sch.SelectMappedChannel(spec.Kind, owner.ID)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error(), "code": "COMPACTION_SOURCE_UNAVAILABLE"})
		return
	}
	defer selection.Permit.Release()
	up := selection.Upstream
	urls := BuildDefaultURLResults(up.GetAllBaseURLs())
	if preferred, ok := sch.GetPreferredBaseURL(conversationID); ok {
		urls = scheduler.PreferBaseURLInResults(urls, preferred)
	}
	attempt := buildProtocolAttempt(c, env, cfg, sch, spec, body, model, stream, "", up, selection.ChannelIndex, start,
		urls, spec.Kind, nil, nil, false)
	attempt.Permit, attempt.SkipVisionLayer = selection.Permit, true
	result := attempt.TryWithModelMappingFailover()
	recordChannelHealth(sch, spec.Kind, selection.ChannelIndex, result.Health, true, spec.LogName, selection.Permit)
	if !result.Handled && !c.Writer.Written() {
		HandleAllKeysFailed(c, false, result.FailoverError, result.LastError, spec.LogName)
	}
}

// prepareCompactionAttempt 必须在普通模型映射之前执行，禁止原生控制跨厂商转换或映射故障转移。
func (a UpstreamAttempt) prepareCompactionAttempt() (UpstreamAttempt, error) {
	r := compactionRequest(a.Context)
	if !r.Native() {
		return a, nil
	}
	native := map[scheduler.ChannelKind]string{scheduler.ChannelKindMessages: "claude", scheduler.ChannelKindResponses: "responses"}
	if a.Upstream.ServiceType != native[a.Kind] || a.Upstream.StripThoughtSignature || a.Upstream.InjectDummyThoughtSignature {
		return a, fmt.Errorf("原生压缩及其历史必须保持原生协议和签名")
	}
	var model string
	if value, exists := a.Context.Get(compactionSourceTargetKey); exists {
		source := value.(compactionSourceTarget)
		if source.channelID != a.Upstream.ID {
			return a, fmt.Errorf("压缩渠道与主会话实际模型来源不一致")
		}
		model = source.model
	} else {
		_, channels := config.ResolveUpstreamModelTargets(a.RequestedModel, a.Upstream)
		if len(channels) > 0 && channels[0] != "" {
			return a, fmt.Errorf("原生压缩不能使用跨渠道模型映射")
		}
		model = config.ResolveUpstreamModel(a.RequestedModel, a.Upstream)
	}
	a.Upstream = a.Upstream.Clone()
	a.Upstream.DefaultModel, a.Upstream.ModelMapping, a.Upstream.ModelMappingChannels = model, nil, nil
	a.AllowModelFailover, a.SkipVisionLayer = false, true
	return a, nil
}
