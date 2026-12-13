package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func (a *attachedHookPipeline) preparePreRequest() (bool, error) {
	a.preRequestMu.Lock()
	defer a.preRequestMu.Unlock()
	if a.preRequestPrepared {
		return a.preRequestEnabled, nil
	}
	enabled := false
	if hook := a.pipeline.preRequest; hook != nil {
		meta := a.currentMetadata()
		snapshot, err := hook.currentSnapshot(meta.safetySettings, meta.safetyRevision)
		if err != nil {
			return false, err
		}
		a.preRequestSnapshot = snapshot
		enabled = snapshot.requestEnabled()
	}
	a.preRequestPrepared, a.preRequestEnabled = true, enabled
	return enabled, nil
}

func (s *contentSafetySnapshot) requestEnabled() bool {
	return s.settings.Enabled && (s.settings.SensitiveWord.Enabled || s.settings.SensitiveInfo.Enabled || s.settings.Credential.Enabled ||
		reversibleRedactionEnabled(s.settings))
}

// 处置模式只决定命中后的行为，不能代替个人信息、凭据或自定义规则的启用开关。
func reversibleRedactionEnabled(settings config.ContentSafetyConfig) bool {
	return settings.Enabled && settings.SensitiveData.Mode == config.ContentSafetyModeMask &&
		(settings.SensitiveInfo.Enabled || settings.Credential.Enabled || settings.CustomRules.Enabled)
}

func runAttachedPreRequestHooks(ctx context.Context, c requestContextGetter, req *http.Request, channelName string, payloadProtocols ...string) error {
	if c == nil || req == nil {
		return nil
	}
	value, exists := c.Get(contentSafetyPipelineKey)
	if !exists || value == nil {
		return nil
	}
	attached, ok := value.(*attachedHookPipeline)
	if !ok || attached == nil || attached.pipeline == nil {
		return fmt.Errorf("内容安全管道绑定数据无效")
	}
	if len(payloadProtocols) > 1 {
		return fmt.Errorf("内容安全只允许一个上游载荷协议")
	}
	enabled, err := attached.preparePreRequest()
	if err != nil {
		return err
	}
	metadata := attached.currentMetadata()
	metadata.redactionVault = attached.vault
	metadata.preRequestSnapshot = attached.preRequestSnapshot
	metadata.ChannelName = channelName
	if metadata.RequestID == "" {
		metadata.RequestID = requestIDFromHeaders(req.Header)
	}
	protocolKey := ""
	if len(payloadProtocols) == 1 {
		protocolKey = payloadProtocols[0]
	}
	metadata.PayloadProtocol = protocolKey
	attached.metadataMu.Lock()
	attached.metadata = metadata
	attached.metadataMu.Unlock()
	if !enabled {
		return nil
	}
	contentType := req.Header.Get("Content-Type")
	if inspected, ok := req.Body.(*checkedPreRequestBody); ok && inspected.owner == attached && inspected.protocol == protocolKey && inspected.contentType == contentType && inspected.Len() == inspected.size && inspected.mappingGeneration == attached.vault.Generation() {
		return nil
	}
	var (
		body                  []byte
		originalContentLength = req.ContentLength
		originalGetBody       = req.GetBody
		originalBodyWasNil    = req.Body == nil
		originalHeaderLength  []string
		hadHeaderLength       bool
	)
	if req.Header != nil {
		originalHeaderLength, hadHeaderLength = req.Header["Content-Length"]
		originalHeaderLength = append([]string(nil), originalHeaderLength...)
	}
	if req.Body != nil {
		var buffered bool
		body, buffered = upstreamreq.BufferedBytes(req)
		if !buffered {
			body, err = io.ReadAll(req.Body)
			if err != nil {
				return fmt.Errorf("读取上游请求体失败: %w", err)
			}
		}
	}
	// 请求级结果缓存：同一请求体的钩子重复执行（vision 层前后 / 故障转移
	// 重试）直接复用上次的处理结果。命中时只重放请求体改写，跳过整套检测。
	inputSHA := sha256.Sum256(body)
	attached.preRequestMu.Lock()
	cached := attached.preRequestCache
	attached.preRequestMu.Unlock()
	if cached != nil && cached.protocol == protocolKey && cached.contentType == contentType && cached.inputSHA == inputSHA && cached.mappingGeneration == attached.vault.Generation() {
		if req.Header != nil && cached.outputContentType != contentType {
			req.Header.Set("Content-Type", cached.outputContentType)
		}
		applyAndMarkPreRequestBody(req, attached, protocolKey, cached.output, cached.changed, body, originalContentLength, originalGetBody, originalBodyWasNil, originalHeaderLength, hadHeaderLength)
		return nil
	}

	result, err := attached.pipeline.RunPreRequest(ctx, metadata, HookResult{
		RequestBody:     body,
		UpstreamRequest: req,
	})
	if err != nil {
		return attached.recordContentSafetyError(ctx, metadata, err)
	}
	if result.UpstreamRequest == nil {
		result.UpstreamRequest = req
	}
	if result.UpstreamRequest != req {
		return fmt.Errorf("请求前 Hook 不允许替换上游请求对象")
	}

	changed := !bytes.Equal(result.RequestBody, body)
	attached.preRequestMu.Lock()
	attached.preRequestCache = &attachedPreRequestCache{
		mappingGeneration: attached.vault.Generation(),
		inputSHA:          inputSHA,
		protocol:          protocolKey,
		output:            result.RequestBody,
		changed:           changed,
		contentType:       contentType,
		outputContentType: req.Header.Get("Content-Type"),
	}
	attached.preRequestMu.Unlock()
	applyAndMarkPreRequestBody(req, attached, protocolKey, result.RequestBody, changed, body, originalContentLength, originalGetBody, originalBodyWasNil, originalHeaderLength, hadHeaderLength)
	return nil
}

func markCheckedPreRequestBody(req *http.Request, owner *attachedHookPipeline, protocol string, body []byte) {
	if req.Body != nil {
		req.Body = newCheckedPreRequestBody(req, owner, protocol, body)
	}
}

func newCheckedPreRequestBody(req *http.Request, owner *attachedHookPipeline, protocol string, body []byte) *checkedPreRequestBody {
	return &checkedPreRequestBody{
		Reader:            bytes.NewReader(body),
		mappingGeneration: owner.vault.Generation(),
		body:              body,
		owner:             owner,
		protocol:          protocol,
		contentType:       req.Header.Get("Content-Type"),
		size:              len(body),
	}
}

// applyAndMarkPreRequestBody 把钩子处理结果写回上游请求并包装为已检查只读正文，
// 避免先构造一次 io.NopCloser(bytes.NewReader) 随即又被替换的冗余分配。
func applyAndMarkPreRequestBody(req *http.Request, owner *attachedHookPipeline, protocol string, output []byte, changed bool, original []byte, originalContentLength int64, originalGetBody func() (io.ReadCloser, error), originalBodyWasNil bool, originalHeaderLength []string, hadHeaderLength bool) {
	if req.Body != nil {
		if err := req.Body.Close(); err != nil {
			log.Printf("[ContentSafety] 关闭旧请求体失败: %v", err)
		}
	}
	if !changed {
		req.ContentLength = originalContentLength
		req.GetBody = originalGetBody
		if req.Header != nil {
			if hadHeaderLength {
				req.Header["Content-Length"] = originalHeaderLength
			} else {
				req.Header.Del("Content-Length")
			}
		}
		if originalBodyWasNil {
			req.Body = nil
			return
		}
		req.Body = newCheckedPreRequestBody(req, owner, protocol, original)
		return
	}
	requestBody := output
	req.ContentLength = int64(len(requestBody))
	req.TransferEncoding = nil
	req.GetBody = func() (io.ReadCloser, error) {
		return upstreamreq.NewImmutableBody(requestBody), nil
	}
	if req.Header != nil {
		req.Header.Set("Content-Length", strconv.Itoa(len(requestBody)))
	}
	req.Body = newCheckedPreRequestBody(req, owner, protocol, requestBody)
}

// RunAttachedPreRequestHooks 对已经构造完成的上游请求执行绑定的请求前 Hook。
// 独立代理入口（例如 Responses Compact）应在每次实际上游发送前调用它。
func RunAttachedPreRequestHooks(ctx context.Context, c requestContextGetter, req *http.Request, channelName string, payloadProtocols ...string) error {
	return runAttachedPreRequestHooks(ctx, c, req, channelName, payloadProtocols...)
}

type contentSafetySnapshot struct {
	revision   uint64
	settings   config.ContentSafetyConfig
	allow      allowlistIndex
	words      *sensitive.WordFilter
	info       *sensitive.InfoDetector
	credential *sensitive.CredentialDetector
	custom     *sensitive.CustomDetector
	memo       safetyDetectionMemo
}

type contentSafetyPreRequestHook struct {
	cfgManager *config.ConfigManager
	recorder   BlockedLogRecorder
	mu         sync.Mutex
	snapshot   atomic.Pointer[contentSafetySnapshot]
}

func (h *contentSafetyPreRequestHook) Run(ctx context.Context, metadata HookContext, result HookResult) (HookResult, error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if h == nil || h.cfgManager == nil {
		return result, fmt.Errorf("内容安全 Hook 未绑定配置管理器")
	}
	snapshot := metadata.preRequestSnapshot
	if snapshot == nil {
		var err error
		snapshot, err = h.currentSnapshot(metadata.safetySettings, metadata.safetyRevision)
		if err != nil {
			return result, err
		}
	}
	if !snapshot.requestEnabled() {
		return result, nil
	}
	if len(result.RequestBody) == 0 || result.UpstreamRequest == nil {
		return result, nil
	}
	segmentsPreReserved := reversibleRedactionEnabled(snapshot.settings) && metadata.redactionVault != nil
	if segmentsPreReserved {
		metadata.redactionVault.ReserveBytes(result.RequestBody)
		if err := metadata.redactionVault.Err(); err != nil {
			return result, err
		}
	}
	protocol := metadata.PayloadProtocol
	if protocol == "" {
		protocol = metadata.APIType
	}
	contentType := result.UpstreamRequest.Header.Get("Content-Type")
	if boundary, ok := codec.MultipartBoundary(contentType); ok {
		return h.runMultipartFormSafety(ctx, metadata, result, snapshot, protocol, boundary)
	}
	if !isJSONContentType(contentType, result.RequestBody) {
		return result, nil
	}

	var payload interface{}
	decoder := json.NewDecoder(bytes.NewReader(result.RequestBody))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return result, fmt.Errorf("解析内容安全请求体失败: %w", err)
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return result, fmt.Errorf("解析内容安全请求体失败: JSON 包含多个顶层值")
		}
		return result, fmt.Errorf("解析内容安全请求体尾部失败: %w", err)
	}
	root, ok := payload.(map[string]interface{})
	if !ok {
		return result, nil
	}
	prompts := make([]string, 0, 4)
	segments, err := extractSafetySegments(protocol, root)
	if err != nil {
		return result, err
	}
	// JSON 路径在解码前已对完整请求体做过一次全量 ReserveText（见上方
	// redactionVault 分支），段文本是请求体的子串，无需逐段重复扫描；
	// vault 为空时全量登记被跳过，仍由 applyContentSafetySegments 逐段补。
	changed, err := applyContentSafetySegments(ctx, metadata, segments, snapshot, h.recorder, &prompts, segmentsPreReserved)
	if err != nil {
		return result, err
	}
	if !changed {
		result.Prompts = prompts
		return result, nil
	}
	body, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return result, fmt.Errorf("序列化内容安全请求体失败: %w", err)
	}
	result.RequestBody = body
	result.Prompts = prompts
	return result, nil
}

func (h *contentSafetyPreRequestHook) storeDisabledSnapshot(settings config.ContentSafetyConfig, rev uint64) {
	if rev == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur := h.snapshot.Load(); cur != nil && cur.revision >= rev {
		return
	}
	h.snapshot.Store(&contentSafetySnapshot{revision: rev, settings: settings})
}

func (h *contentSafetyPreRequestHook) currentSnapshot(requestSettings *config.ContentSafetyConfig, requestRevision uint64) (*contentSafetySnapshot, error) {
	if h.cfgManager == nil {
		return nil, fmt.Errorf("内容安全 Hook 未绑定配置管理器")
	}
	if requestSettings == nil {
		if rev := h.cfgManager.ContentSafetyRevision(); rev > 0 {
			if cur := h.snapshot.Load(); cur != nil && cur.revision == rev {
				return cur, nil
			}
		}
	} else if requestRevision > 0 {
		if cur := h.snapshot.Load(); cur != nil && cur.revision == requestRevision {
			return cur, nil
		}
	}
	var (
		settings config.ContentSafetyConfig
		rev      uint64
	)
	if requestSettings != nil {
		settings = *requestSettings
		rev = requestRevision
	} else {
		settings, rev = h.cfgManager.GetContentSafetySnapshot()
	}
	if !settings.Enabled {
		disabled := &contentSafetySnapshot{revision: rev, settings: settings}
		if rev > 0 {
			h.storeDisabledSnapshot(settings, rev)
		}
		return disabled, nil
	}
	current := h.snapshot.Load()
	if current != nil && ((rev > 0 && current.revision == rev) || (rev == 0 && reflect.DeepEqual(current.settings, settings))) {
		return current, nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	current = h.snapshot.Load()
	if current != nil && ((rev > 0 && current.revision == rev) || (rev == 0 && reflect.DeepEqual(current.settings, settings))) {
		return current, nil
	}
	words, err := sensitive.NewWordFilter(settings.SensitiveWord)
	if err != nil {
		return nil, fmt.Errorf("初始化敏感词检测器失败: %w", err)
	}
	info, err := sensitive.NewInfoDetector(settings.SensitiveInfo)
	if err != nil {
		return nil, fmt.Errorf("初始化敏感信息检测器失败: %w", err)
	}
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	if err != nil {
		return nil, fmt.Errorf("初始化凭据检测器失败: %w", err)
	}
	custom, err := sensitive.NewCustomDetector(settings.CustomRules)
	if err != nil {
		return nil, fmt.Errorf("初始化自定义规则检测器失败: %w", err)
	}
	next := &contentSafetySnapshot{revision: rev, settings: settings, allow: buildAllowlistIndex(settings), words: words, info: info, credential: credential, custom: custom}
	if current == nil || rev == 0 || rev >= current.revision {
		h.snapshot.Store(next)
	}
	return next, nil
}

func isJSONContentType(contentType string, body []byte) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		return true
	}
	if strings.HasPrefix(mediaType, "multipart/") || mediaType == "application/x-www-form-urlencoded" {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}
