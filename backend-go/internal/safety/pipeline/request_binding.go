package pipeline

import "context"

// RequestBinding 保存当前请求唯一的安全管道绑定；没有通用键值容器。
type RequestBinding struct {
	Ctx      context.Context
	attached *attachedHookPipeline
}

func (b *RequestBinding) RequestContext() context.Context { return b.Ctx }
func (b *RequestBinding) Get(key string) (any, bool) {
	if b == nil || key != contentSafetyPipelineKey || b.attached == nil {
		return nil, false
	}
	return b.attached, true
}
func (b *RequestBinding) Set(key string, value any) {
	if key != contentSafetyPipelineKey {
		panic("安全请求绑定不支持其他状态")
	}
	if value == nil {
		b.attached = nil
	} else {
		b.attached = value.(*attachedHookPipeline)
	}
}
