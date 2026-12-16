package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

const contentSafetyPipelineKey = "__content_safety_hook_pipeline"

type attachedHookPipeline struct {
	pipeline        *Pipeline
	vault           *sensitive.Vault
	metadataMu      sync.RWMutex
	metadata        HookContext
	streamMu        sync.Mutex
	stream          *sensitive.StreamCmdScanner
	toolArgs        map[string]*streamToolArgumentState
	toolDelivery    []string
	restorers       map[string]*sensitive.StreamRestorer
	restorePending  map[string]streamRestoreTemplate
	restoreErr      error
	vetoGuard       *StreamVetoGuard
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	// allowedCommands 记录本请求中已放行的完整命令身份（streamMu 保护），
	// 避免同一完整脚本的多条规则重复送审和注册否决窗口。
	allowedCommands map[string]struct{}
	// streamCredential / streamMaskMode 在流式扫描器初始化时从配置快照固化
	//（streamMu 保护）。流式生命周期内配置热重载不再生效——与 stream 扫描器
	// 同一约定；换来的是凭据扫描不再逐 chunk 取配置快照（深拷贝 + DeepEqual）。
	streamCredential *sensitive.CredentialDetector
	streamAllow      allowlistIndex
	streamMaskMode   string
	streamSettings   config.ContentSafetyConfig
	streamDetector   *sensitive.CmdDetector
	// preRequestMu 保护 preRequestCache：同一请求的请求前钩子在一次代理里
	// 会执行多次（入口 + vision 层前后 + 故障转移重试），按输入体指纹缓存
	// 处理结果，重复执行直接复用，避免多次 JSON 解析与全量正则扫描。
	// 配置热重载在请求中途不生效——同一请求内保持一致的处置是更可预期的
	// 语义，变更自下一请求起生效。
	preRequestMu       sync.Mutex
	preRequestCache    *attachedPreRequestCache
	preRequestSnapshot *contentSafetySnapshot
	preRequestPrepared bool
	preRequestEnabled  bool
}

// attachedPreRequestCache 是请求级请求前钩子的结果缓存。
type attachedPreRequestCache struct {
	mappingGeneration int
	inputSHA          [sha256.Size]byte
	protocol          string // payloadProtocols[0]，空表示默认
	output            []byte // 处理后的请求体
	changed           bool   // 处理是否改动了请求体
	contentType       string
	outputContentType string
}

type checkedPreRequestBody struct {
	*bytes.Reader
	mappingGeneration int
	body              []byte
	owner             *attachedHookPipeline
	protocol          string
	contentType       string
	size              int
}

func (b *checkedPreRequestBody) Close() error { return nil }

// ImmutableBytes 实现 upstreamreq.ImmutableBytesBody，仅在正文尚未被消费时允许只读借用。
func (b *checkedPreRequestBody) ImmutableBytes() ([]byte, bool) {
	if b == nil || b.Reader == nil || b.Len() != b.size {
		return nil, false
	}
	return b.body, true
}

// PreparedRequestBody 返回当前请求尚未消费的 Hook 处理结果，只读借用原字节。
// 只检查请求自身的正文包装，不读取共享结果缓存，避免拿到其他上游尝试的正文。
func PreparedRequestBody(req *http.Request) ([]byte, bool) {
	if req == nil {
		return nil, false
	}
	body, ok := req.Body.(*checkedPreRequestBody)
	if !ok || body.owner == nil || body.Len() != body.size || body.contentType != req.Header.Get("Content-Type") || body.mappingGeneration != body.owner.vault.Generation() {
		return nil, false
	}
	return body.body, true
}

type requestContextSetter interface {
	requestContextGetter
	Set(string, any)
}

type requestContextGetter interface {
	RequestContext() context.Context
	Get(string) (any, bool)
}

// AttachHookPipeline 将内容安全 Hook 管道绑定到当前请求。入口解析请求后调用，
// 请求前检查会在最终上游载荷生成后、Vision 处理前后各执行一次。
func AttachHookPipeline(c requestContextSetter, pipeline *Pipeline, metadata HookContext) {
	if c == nil || pipeline == nil {
		return
	}
	var preCached *contentSafetySnapshot
	if hook := pipeline.preRequest; hook != nil && hook.cfgManager != nil {
		if rev := hook.cfgManager.ContentSafetyRevision(); rev > 0 {
			if cur := hook.snapshot.Load(); cur != nil && cur.revision == rev {
				if !cur.settings.Enabled {
					c.Set(contentSafetyPipelineKey, nil)
					return
				}
				metadata.safetySettings = &cur.settings
				metadata.safetyRevision = rev
				metadata.preRequestSnapshot = cur
				preCached = cur
			}
		}
		if metadata.safetySettings == nil {
			settings, snapRev := hook.cfgManager.GetContentSafetySnapshot()
			if !settings.Enabled {
				if snapRev > 0 {
					hook.storeDisabledSnapshot(settings, snapRev)
				}
				// 关闭时不创建请求级安全状态，所有绑定钩子直接透传，规则草稿保持不变。
				c.Set(contentSafetyPipelineKey, nil)
				return
			}
			metadata.safetySettings = &settings
			metadata.safetyRevision = snapRev
		}
	}
	if metadata.safetySettings != nil && !metadata.safetySettings.Enabled {
		c.Set(contentSafetyPipelineKey, nil)
		return
	}
	if metadata.eventDeduper == nil {
		metadata.eventDeduper = newSafetyEventDeduper()
	}
	var vetoGuard *StreamVetoGuard
	if metadata.safetySettings == nil ||
		(pipeline.cmdGate != nil && metadata.safetySettings.DangerousCmd.Enabled && metadata.safetySettings.DangerousCmd.AIGate.Enabled) {
		vetoGuard = newStreamVetoGuard()
	}
	lifecycleCtx, lifecycleCancel := context.WithCancel(c.RequestContext())
	attached := &attachedHookPipeline{
		pipeline:        pipeline,
		metadata:        metadata,
		vetoGuard:       vetoGuard,
		lifecycleCtx:    lifecycleCtx,
		lifecycleCancel: lifecycleCancel,
	}
	if preCached != nil {
		attached.preRequestSnapshot = preCached
		attached.preRequestPrepared = true
		attached.preRequestEnabled = preCached.requestEnabled()
	}
	// 模式与映射库由同一请求快照决定，后续热更新只影响新请求。
	if metadata.safetySettings != nil && reversibleRedactionEnabled(*metadata.safetySettings) && pipeline.mappingStore != nil {
		attached.vault = pipeline.mappingStore.NewScopedVault(lifecycleCtx, metadata.RedactionScope, attached.recordRestoreMiss)
	} else {
		attached.vault = sensitive.NewVaultWithContext(lifecycleCtx)
	}
	attached.metadata.redactionVault = attached.vault
	attached.metadata.auditStore = pipeline.mappingStore
	c.Set(contentSafetyPipelineKey, attached)
}

// NewContentSafetyPipeline 创建带敏感词和敏感信息请求前 Hook 的管道。
// 设置在每次请求时从 ConfigManager 读取，文件热重载无需重建路由。
func NewContentSafetyPipeline(cfgManager *config.ConfigManager) *Pipeline {
	return NewContentSafetyPipelineWithRecorder(cfgManager, nil)
}

// ResolveContentSafetyPipeline 解析入口注入的共享管道。
// 不传参数时保留旧 Handler 调用合同，仍创建完整的检测管道；主进程必须传入
// 带 BlockedLogRecorder 的共享实例，确保拦截事件可以持久化。
func ResolveContentSafetyPipeline(cfgManager *config.ConfigManager, pipelines ...*Pipeline) *Pipeline {
	if len(pipelines) > 1 {
		panic("每个协议入口只能注入一个内容安全管道")
	}
	if len(pipelines) == 1 {
		if pipelines[0] == nil {
			panic("注入的内容安全管道不能为空")
		}
		return pipelines[0]
	}
	return NewContentSafetyPipeline(cfgManager)
}

// NewContentSafetyPipelineWithRecorder 创建内容安全管道并注入统一拦截记录器。
// 可选注入危险命令 AI 闸门（CmdGate）：nil 或未启用时保持"命中即拦截"的既有行为。
func NewContentSafetyPipelineWithRecorder(cfgManager *config.ConfigManager, recorder BlockedLogRecorder, cmdGate ...*CmdGate) *Pipeline {
	var gate *CmdGate
	if len(cmdGate) > 0 {
		gate = cmdGate[0]
	}
	return NewContentSafetyPipelineWithMappingStore(cfgManager, recorder, gate, nil)
}

func NewContentSafetyPipelineWithMappingStore(cfgManager *config.ConfigManager, recorder BlockedLogRecorder, cmdGate *CmdGate, mappingStore *sensitive.MappingStore) *Pipeline {
	pipeline := NewPipeline()
	pipeline.blockedLogRecorder = recorder
	pipeline.cmdGate = cmdGate
	pipeline.mappingStore = mappingStore
	pipeline.preRequest = &contentSafetyPreRequestHook{cfgManager: cfgManager, recorder: recorder}
	pipeline.postResponse = &contentSafetyPostResponseHook{cfgManager: cfgManager, recorder: recorder, gate: cmdGate}
	return pipeline
}

// RunAttachedPostResponseHooks 在协议将非流式响应写回客户端前执行响应 Hook。
func RunAttachedPostResponseHooks(ctx context.Context, c requestContextGetter, body []byte, response *http.Response) ([]byte, error) {
	if c == nil {
		return body, nil
	}
	value, exists := c.Get(contentSafetyPipelineKey)
	if !exists || value == nil {
		return body, nil
	}
	attached, ok := value.(*attachedHookPipeline)
	if !ok || attached == nil || attached.pipeline == nil {
		return body, wrapContentSafetyHookError(fmt.Errorf("内容安全管道绑定数据无效"))
	}
	metadata := attached.currentMetadata()
	result, err := attached.pipeline.RunPostResponse(ctx, metadata, HookResult{
		ResponseBody:     body,
		UpstreamResponse: response,
	})
	if err != nil {
		return body, wrapContentSafetyHookError(attached.recordContentSafetyError(ctx, metadata, err))
	}
	restored, err := RestoreAttachedResponseBody(c, result.ResponseBody)
	if err != nil {
		return body, wrapContentSafetyHookError(err)
	}
	return restored, nil
}

// RestoreAttachedResponseBody 仅执行请求级占位符还原，供非 2xx 错误等不会进入
// PostResponse 管道的响应出口复用。
func RestoreAttachedResponseBody(c requestContextGetter, body []byte) ([]byte, error) {
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil || attached.vault == nil {
		return body, err
	}
	settings := attached.currentMetadata().safetySettings
	if settings != nil && !reversibleRedactionEnabled(*settings) && !attached.vault.CanRestore() {
		return body, nil
	}
	return attached.vault.RestoreJSON(body)
}

// MaskAttachedText 使用当前请求已经建立的映射脱敏协议解析阶段提前提取的文本。
func MaskAttachedText(c requestContextGetter, text string) (string, error) {
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil || attached.vault == nil {
		return text, err
	}
	masked := attached.vault.MaskKnown(text)
	return masked, attached.vault.Err()
}

// AssignAttachedConversation 将当前请求的内容安全事件关联到内部会话，并更新
// 后续上游尝试和响应流使用的 Hook 元数据。
func AssignAttachedConversation(ctx context.Context, c requestContextGetter, conversationID string) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil
	}
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil {
		return err
	}
	attached.metadataMu.Lock()
	attached.metadata.ConversationID = conversationID
	requestID := attached.metadata.RequestID
	deduper := attached.metadata.eventDeduper
	attached.metadataMu.Unlock()
	assigner, ok := attached.pipeline.blockedLogRecorder.(blockedLogConversationAssigner)
	if !ok || requestID == "" || !deduper.hasUnassigned() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, gateStoreTimeout)
	defer cancel()
	if err := assigner.AssignConversation(ctx, requestID, conversationID); err != nil {
		return err
	}
	deduper.markAssigned()
	return nil
}

// ClearAttachedSensitiveData 在请求统一退出路径释放明文映射和流式还原状态。
func ClearAttachedSensitiveData(c requestContextGetter) {
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil {
		return
	}
	if attached.lifecycleCancel != nil {
		attached.lifecycleCancel()
	}
	attached.streamMu.Lock()
	attached.restorers = nil
	attached.restorePending = nil
	attached.restoreErr = nil
	attached.toolArgs = nil
	attached.toolDelivery = nil
	attached.stream = nil
	attached.streamCredential = nil
	attached.streamMaskMode = ""
	attached.streamSettings = config.ContentSafetyConfig{}
	attached.streamDetector = nil
	attached.allowedCommands = nil
	attached.streamMu.Unlock()
	attached.preRequestMu.Lock()
	attached.preRequestCache = nil
	attached.preRequestMu.Unlock()
	if attached.vault != nil {
		attached.vault.Clear()
	}
}

// ResetAttachedStreamRestoration 在新的上游尝试开始前丢弃上一尝试的分片状态，
// 但保留请求级 Vault，使重试和渠道故障转移继续使用同一批占位符。
func ResetAttachedStreamRestoration(c requestContextGetter) error {
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil {
		return err
	}
	attached.streamMu.Lock()
	attached.restorers = nil
	attached.restorePending = nil
	attached.restoreErr = nil
	attached.toolArgs = nil
	attached.toolDelivery = nil
	attached.stream = nil
	attached.streamDetector = nil
	attached.streamCredential = nil
	attached.allowedCommands = nil
	attached.streamMu.Unlock()
	return nil
}

func (a *attachedHookPipeline) currentMetadata() HookContext {
	if a == nil {
		return HookContext{}
	}
	a.metadataMu.RLock()
	defer a.metadataMu.RUnlock()
	return a.metadata
}

func (a *attachedHookPipeline) recordContentSafetyError(ctx context.Context, metadata HookContext, err error) error {
	if a == nil || a.pipeline == nil || a.pipeline.blockedLogRecorder == nil {
		return err
	}
	safetyErr := ContentSafetyErrorFrom(err)
	if safetyErr == nil || safetyErr.audited {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, gateStoreTimeout)
	defer cancel()
	_, recordErr := a.pipeline.blockedLogRecorder.Record(ctx, sensitive.BlockedLog{
		APIType:        metadata.APIType,
		BlockType:      safetyErr.BlockType,
		RuleName:       safetyErr.RuleName,
		PromptSnippet:  safetyErr.Snippet,
		Command:        safetyErr.Command,
		CommandHash:    safetyErr.CommandHash,
		MaskRef:        safetyErr.MaskRef,
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
		AIReview:       safetyErr.AIReview,
	})
	if recordErr == nil {
		safetyErr.audited = true
		if metadata.ConversationID == "" {
			metadata.eventDeduper.markUnassigned()
		}
		return err
	}
	recordErr = fmt.Errorf("写入内容安全拦截记录失败: %w", recordErr)
	log.Printf("[ContentSafety] %v", recordErr)
	return errors.Join(err, recordErr)
}

func requestIDFromHeaders(header http.Header) string {
	if header == nil {
		return ""
	}
	for _, name := range []string{"X-Request-Id", "X-Oai-Request-Id", "Request-Id"} {
		if requestID := strings.TrimSpace(header.Get(name)); requestID != "" {
			return requestID
		}
	}
	return ""
}
