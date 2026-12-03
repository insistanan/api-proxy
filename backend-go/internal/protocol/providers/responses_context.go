package providers

import (
	"context"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/protocol/types"
)

// ResponseSessions 只暴露本次转换所需的历史读取能力。
type ResponseSessions interface {
	GetOrCreateSessionForConversation(context.Context, string, string) (*types.Session, error)
	ResponseOwner(context.Context, string) (string, bool, error)
}

type ResponseChains interface {
	Get(string) (*upstreamcontrol.ResponseChainState, bool)
	Set(string, upstreamcontrol.ResponseChainState)
	Clear(string)
}

// CacheLease 的提交策略由编排层绑定；转换器不访问注册表或持久化对象。
type CacheLease struct{ Commit func(func()) bool }

func (l *CacheLease) Store(write func()) bool {
	if l == nil || l.Commit == nil {
		write()
		return true
	}
	return l.Commit(write)
}

type cacheLeaseKey struct{}

func WithCacheLease(ctx context.Context, commit func(func()) bool) context.Context {
	return context.WithValue(ctx, cacheLeaseKey{}, &CacheLease{Commit: commit})
}
func CacheLeaseFrom(ctx context.Context) *CacheLease {
	if ctx == nil {
		return nil
	}
	lease, _ := ctx.Value(cacheLeaseKey{}).(*CacheLease)
	return lease
}
