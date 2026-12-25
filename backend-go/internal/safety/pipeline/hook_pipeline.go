package pipeline

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// HookContext 是一次管道执行期间保持不变的请求元数据。
type HookContext struct {
	APIType            string
	PayloadProtocol    string
	Model              string
	Stream             bool
	RequestID          string
	ConversationID     string
	RedactionScope     string
	ChannelName        string
	eventDeduper       *safetyEventDeduper
	redactionVault     *sensitive.Vault
	auditStore         *sensitive.MappingStore
	preRequestSnapshot *contentSafetySnapshot
	safetySettings     *config.ContentSafetyConfig
	safetyRevision     uint64
	auditBatch         *safetyAuditBatch
}

// 独立执行处理器时可不提供请求级去重器；AttachHookPipeline 会为代理请求创建共享实例。
type safetyEventDeduper struct {
	mu         sync.Mutex
	seen       map[[sha256.Size]byte]struct{}
	unassigned bool
}

func newSafetyEventDeduper() *safetyEventDeduper {
	return &safetyEventDeduper{}
}

func (d *safetyEventDeduper) contains(key string) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	if len(d.seen) == 0 {
		d.mu.Unlock()
		return false
	}
	_, exists := d.seen[sha256String(key)]
	d.mu.Unlock()
	return exists
}

func (d *safetyEventDeduper) mark(key string, unassigned bool) {
	if d == nil {
		return
	}
	hash := sha256String(key)
	d.mu.Lock()
	if d.seen == nil {
		d.seen = make(map[[sha256.Size]byte]struct{}, 4)
	}
	d.seen[hash] = struct{}{}
	if unassigned {
		d.unassigned = true
	}
	d.mu.Unlock()
}

func (d *safetyEventDeduper) hasUnassigned() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.unassigned
}

func (d *safetyEventDeduper) markAssigned() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.unassigned = false
	d.mu.Unlock()
}

func (d *safetyEventDeduper) markUnassigned() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.unassigned = true
	d.mu.Unlock()
}

// HookResult 承载 Hook 可变更并传递给后续 Hook 的数据。
// 调用方应为每次请求创建独立实例，不应在并发请求之间复用。
type HookResult struct {
	RequestBody     []byte
	UpstreamRequest *http.Request
	ResponseBody    []byte
}

// BlockedLogRecorder 是内容安全管道写入拦截事件所需的最小存储接口。
// sensitive.BlockedStore 满足该接口，测试可注入轻量实现验证错误路径。
type BlockedLogRecorder interface {
	Record(context.Context, sensitive.BlockedLog) (sensitive.BlockedLog, error)
}

type blockedLogConversationAssigner interface {
	AssignConversation(context.Context, string, string) error
}

type hookExecutionError struct {
	stage string
	hook  string
	err   error
}

func (e *hookExecutionError) Error() string {
	return fmt.Sprintf("%s 阶段 Hook %q 执行失败: %v", e.stage, e.hook, e.err)
}

func (e *hookExecutionError) Unwrap() error {
	return e.err
}

// Pipeline 在构造时装配请求前和响应后两个内置处理器，供并发请求共享。
// 处理器自行管理配置快照，管道不提供动态注册或优先级编排。
type Pipeline struct {
	preRequest         *contentSafetyPreRequestHook
	postResponse       *contentSafetyPostResponseHook
	blockedLogRecorder BlockedLogRecorder
	cmdGate            *CmdGate
	mappingStore       *sensitive.MappingStore
}

func NewPipeline() *Pipeline {
	return &Pipeline{}
}

// RunPreRequest 执行内置请求前处理器；失败时保留输入并返回带阶段信息的错误。
func (p *Pipeline) RunPreRequest(ctx context.Context, metadata HookContext, initial HookResult) (HookResult, error) {
	if p == nil {
		return initial, fmt.Errorf("Hook 管道不能为空")
	}
	if ctx == nil {
		return initial, fmt.Errorf("Hook 执行上下文不能为空")
	}
	if p.preRequest == nil {
		return initial, nil
	}
	result, err := p.preRequest.Run(ctx, metadata, initial)
	if err != nil {
		return initial, &hookExecutionError{stage: "pre_request", hook: "content-safety", err: err}
	}
	return result, nil
}

// RunPostResponse 执行内置响应后处理器；失败时保留输入并返回带阶段信息的错误。
func (p *Pipeline) RunPostResponse(ctx context.Context, metadata HookContext, initial HookResult) (HookResult, error) {
	if p == nil {
		return initial, fmt.Errorf("Hook 管道不能为空")
	}
	if ctx == nil {
		return initial, fmt.Errorf("Hook 执行上下文不能为空")
	}
	if p.postResponse == nil {
		return initial, nil
	}
	result, err := p.postResponse.Run(ctx, metadata, initial)
	if err != nil {
		return initial, &hookExecutionError{stage: "post_response", hook: "response-content-safety", err: err}
	}
	return result, nil
}
