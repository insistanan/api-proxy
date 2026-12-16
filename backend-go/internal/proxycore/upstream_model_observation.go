package proxycore

import (
	"net/http"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
)

// 图片工具的主模型与生图模型不是同一维度，只对对话渠道比较声明。
func (a UpstreamAttempt) observesModels() bool {
	if a.LogContext.RequestLogStore == nil {
		return false
	}
	switch a.Kind {
	case scheduler.ChannelKindMessages, scheduler.ChannelKindResponses, scheduler.ChannelKindChat, scheduler.ChannelKindGemini:
		return true
	}
	return false
}

// sentUpstreamModel 只借用实际出站载荷，不为记录日志消费或重建请求体。
func sentUpstreamModel(req *http.Request, protocol string) string {
	if protocol == "gemini" {
		path := req.URL.Path
		modelPath, ok := strings.CutSuffix(path, ":generateContent")
		if !ok {
			modelPath, ok = strings.CutSuffix(path, ":streamGenerateContent")
		}
		if !ok {
			return ""
		}
		if _, model, found := strings.Cut(modelPath, "/models/"); found {
			return codec.ModelNameForLog(model)
		}
		if _, model, found := strings.Cut(modelPath, "/tunedModels/"); found && model != "" {
			return codec.ModelNameForLog("tunedModels/" + model)
		}
		return ""
	}
	body, ok := upstreamreq.BufferedBytes(req)
	if !ok {
		return ""
	}
	return codec.ModelNameForLog(gjson.GetBytes(body, "model").Str)
}

// 上游返回的名称不可信，避免把回显的渠道密钥写入调用摘要。
func (o *availabilityObservation) modelsForLog() (sent, reported string, conflict bool) {
	sent = o.sentModel
	reported, conflict = o.responseModel.Snapshot()
	if o.apiKey != "" {
		if strings.Contains(sent, o.apiKey) {
			sent = ""
		}
		if strings.Contains(reported, o.apiKey) {
			reported, conflict = "", false
		}
	}
	return sent, reported, conflict
}

func (a UpstreamAttempt) observeResponseModel(resp *http.Response) {
	o := currentAvailabilityObservation(a.Context)
	if o == nil || !a.observesModels() {
		return
	}
	stream := a.IsStream
	if hasStreamOverride(resp.Request, o.upstream) {
		stream = o.upstream.ResolveStreamMode(stream)
	}
	ctx, observer := codec.WithResponseModelObserver(a.Context.Request.Context(), o.upstream.ServiceType, stream)
	o.responseModel = observer
	a.Context.Request = a.Context.Request.WithContext(ctx)
}
