package logger

import (
	"strings"

	"github.com/tidwall/gjson"
)

type parsedRequestStatRow struct {
	success             bool
	retried             bool
	stream              bool
	hasInputTotal       bool
	inputTotalTokens    int64
	inputTokens         int64
	outputTokens        int64
	cacheCreationTokens int64
	cacheReadTokens     int64
	durationMs          float64
	firstTokenMs        float64
	tps                 float64
	channelName         string
	channelIndexRaw     string
	hasChannelIndex     bool
	model               string
	resolvedModel       string
	sentUpstreamModel   string
	responseModel       string
	status              string
	errorType           string
	errorMessage        string
	baseURL             string
	keyMask             string
	attemptID           string
	conversationID      string
}

func parseRequestStatPayload(payload string) parsedRequestStatRow {
	var r parsedRequestStatRow
	gjson.Parse(payload).ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "success":
			r.success = value.Bool()
		case "retried":
			r.retried = value.Bool()
		case "stream":
			r.stream = value.Bool()
		case "inputTotalTokens":
			if value.Type != gjson.Null {
				r.hasInputTotal = true
				r.inputTotalTokens = value.Int()
			}
		case "inputTokens":
			r.inputTokens = value.Int()
		case "outputTokens":
			r.outputTokens = value.Int()
		case "cacheCreationTokens":
			r.cacheCreationTokens = value.Int()
		case "cacheReadTokens":
			r.cacheReadTokens = value.Int()
		case "durationMs":
			r.durationMs = value.Float()
		case "firstTokenMs":
			r.firstTokenMs = value.Float()
		case "tps":
			r.tps = value.Float()
		case "channelName":
			if value.Type == gjson.String {
				r.channelName = value.Str
			}
		case "channelIndex":
			if value.Type != gjson.Null {
				r.hasChannelIndex = true
				r.channelIndexRaw = value.String()
			}
		case "model":
			if value.Type == gjson.String {
				r.model = value.Str
			}
		case "resolvedModel":
			if value.Type == gjson.String {
				r.resolvedModel = value.Str
			}
		case "sentUpstreamModel":
			if value.Type == gjson.String {
				r.sentUpstreamModel = value.Str
			}
		case "upstreamResponseModel":
			if value.Type == gjson.String {
				r.responseModel = value.Str
			}
		case "status":
			if value.Type == gjson.String {
				r.status = value.Str
			}
		case "errorType":
			if value.Type == gjson.String {
				r.errorType = value.Str
			}
		case "errorMessage":
			if value.Type == gjson.String {
				r.errorMessage = value.Str
			}
		case "baseUrl":
			if value.Type == gjson.String {
				r.baseURL = value.Str
			}
		case "keyMask":
			if value.Type == gjson.String {
				r.keyMask = value.Str
			}
		case "attemptId":
			if value.Type == gjson.String {
				r.attemptID = value.Str
			}
		case "conversationId":
			if value.Type == gjson.String {
				r.conversationID = value.Str
			}
		}
		return true
	})
	return r
}

func (r *parsedRequestStatRow) normalizedInput() int64 {
	if r.hasInputTotal {
		return r.inputTotalTokens
	}
	if r.cacheReadTokens > r.inputTokens {
		return r.inputTokens + r.cacheReadTokens + r.cacheCreationTokens
	}
	return max(r.inputTokens, r.cacheReadTokens+r.cacheCreationTokens)
}

func (r *parsedRequestStatRow) channelLabel() string {
	if r.channelName != "" {
		return r.channelName
	}
	if r.hasChannelIndex {
		return "#" + r.channelIndexRaw
	}
	return "#?"
}

func (r *parsedRequestStatRow) modelLabel(apiType string) string {
	// 搜索请求没有模型维度，用搜索渠道名归属，避免落进“未知模型”。
	if r.resolvedModel == "" && r.model == "" && apiType == "search" && r.channelName != "" {
		return r.channelName
	}
	if r.resolvedModel != "" {
		return r.resolvedModel
	}
	if r.model != "" {
		return r.model
	}
	return "未知模型"
}

func (r *parsedRequestStatRow) statusLabel() string {
	switch r.status {
	case "success":
		return "completed"
	case "error":
		return "failed"
	case "":
		return "unknown"
	default:
		return r.status
	}
}

func (r *parsedRequestStatRow) isError() bool {
	return !r.success || r.errorMessage != ""
}

func (r *parsedRequestStatRow) errorLabel() string {
	if r.errorType != "" {
		return r.errorType
	}
	return "unknown_error"
}

func (r *parsedRequestStatRow) upstreamLabel() string {
	if r.baseURL != "" {
		return r.baseURL
	}
	return "未记录"
}

func (r *parsedRequestStatRow) keyMaskLabel() string {
	if r.keyMask != "" {
		return r.keyMask
	}
	return "未记录"
}

type preparedStatsFilter struct {
	from        int64
	to          int64
	apiType     string
	channel     string
	model       string
	status      string
	errorType   string
	upstream    string
	keyMask     string
	searchLower string
	dimSort     string
}

func prepareStatsFilter(filter RequestStatsFilter) preparedStatsFilter {
	return preparedStatsFilter{
		from:        filter.From,
		to:          filter.To,
		apiType:     strings.ToLower(strings.TrimSpace(filter.APIType)),
		channel:     strings.TrimSpace(filter.Channel),
		model:       strings.TrimSpace(filter.Model),
		status:      strings.TrimSpace(filter.Status),
		errorType:   strings.TrimSpace(filter.ErrorType),
		upstream:    strings.TrimSpace(filter.Upstream),
		keyMask:     strings.TrimSpace(filter.KeyMask),
		searchLower: strings.ToLower(strings.TrimSpace(filter.Search)),
		dimSort:     filter.DimensionSort,
	}
}

func (f *preparedStatsFilter) matches(requestID string, r *parsedRequestStatRow, ch, model, status, errLabel, upstream, keyMask string) bool {
	if f.channel != "" && ch != f.channel {
		return false
	}
	if f.model != "" && model != f.model {
		return false
	}
	if f.status != "" && status != f.status {
		return false
	}
	if f.errorType != "" && (!r.isError() || errLabel != f.errorType) {
		return false
	}
	if f.upstream != "" && upstream != f.upstream {
		return false
	}
	if f.keyMask != "" && keyMask != f.keyMask {
		return false
	}
	if f.searchLower != "" {
		haystack := strings.ToLower(
			requestID + " " + r.attemptID + " " + r.conversationID + " " +
				r.channelName + " " + r.model + " " + r.resolvedModel + " " +
				r.sentUpstreamModel + " " + r.responseModel + " " + r.errorMessage,
		)
		if !strings.Contains(haystack, f.searchLower) {
			return false
		}
	}
	return true
}
