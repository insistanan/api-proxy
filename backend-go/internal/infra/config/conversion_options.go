package config

import "insistanan/api-proxy/internal/infra/conversion"

// ConversionOptions 在编排与协议边界投影快照，不向转换器暴露完整配置。
func (u *UpstreamConfig) ConversionOptions() *conversion.ConversionOptions {
	if u == nil {
		return nil
	}
	compatibility, identity := u.ResolveClientIdentity()
	return &conversion.ConversionOptions{
		ID: u.ID, Name: u.Name, BaseURL: u.GetEffectiveBaseURL(), ServiceType: u.ServiceType,
		DefaultModel: u.DefaultModel, UseFullURL: u.UseFullURL, ModelMapping: u.ModelMapping,
		IncludeHistoryThinking:      u.IncludeHistoryThinking,
		DisablePromptCacheInjection: u.DisablePromptCacheInjection, DisablePromptCacheKey: u.DisablePromptCacheKey,
		RequireReasoningContent: u.RequireReasoningContent, ParseEmbeddedReasoning: u.ParseEmbeddedReasoning,
		EnablePreviousResponseID: u.EnablePreviousResponseID,
		StripThoughtSignature:    u.StripThoughtSignature, InjectDummyThoughtSignature: u.InjectDummyThoughtSignature,
		ReasoningOutputMode: u.ReasoningOutputMode, ReasoningEffort: u.ReasoningEffort, PersistentMode: u.PersistentMode,
		ExtraParams:       u.ExtraParams,
		ParsedExtraParams: u.parsedExtraParams,
		Compatibility:     compatibility, ClientIdentity: identity,
		ResolveModel: func(model string) string { return ResolveUpstreamModel(model, u) },
		Identity:     u.RequestIdentity,
	}
}
