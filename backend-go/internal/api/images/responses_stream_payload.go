package images

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters/toimages"
	"insistanan/api-proxy/internal/protocol/types"
)

// responsesImageEvent 只保留转换所需的字段视图，不构建包含全部 base64 的对象树。
type responsesImageEvent struct {
	Type         string
	ImageJSON    string
	PartialIndex int64
	OutputFormat string
	Item         gjson.Result
	Response     gjson.Result
	Error        gjson.Result
	Message      string
}

func parseResponsesImageEvent(raw, name string) (responsesImageEvent, error) {
	if !gjson.Valid(raw) {
		return responsesImageEvent{}, fmt.Errorf("Responses 图片事件不是有效的 JSON")
	}
	root := gjson.Parse(raw)
	if !root.IsObject() {
		return responsesImageEvent{}, fmt.Errorf("Responses 图片事件必须是 JSON 对象")
	}
	event := responsesImageEvent{Type: name}
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "type":
			event.Type = value.Str
		case "partial_image_b64":
			if value.Type == gjson.String && value.Raw != `""` {
				event.ImageJSON = value.Raw
			}
		case "partial_image_index":
			event.PartialIndex = value.Int()
		case "output_format":
			event.OutputFormat = value.Str
		case "item":
			event.Item = value
		case "response":
			event.Response = value
		case "error":
			event.Error = value
		case "message":
			event.Message = value.Str
		}
		return true
	})
	if name != "" && event.Type != name {
		return responsesImageEvent{}, fmt.Errorf("Responses SSE 事件名 %q 与 type %q 不一致", name, event.Type)
	}
	return event, nil
}

func imageItemFromJSON(raw gjson.Result) toimages.ImageItem {
	var item toimages.ImageItem
	raw.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "id":
			item.ID = value.Str
		case "type":
			item.Type = value.Str
		case "status":
			item.Status = value.Str
		case "result":
			if value.Type == gjson.String && value.Raw != `""` {
				item.ResultJSON = value.Raw
			}
		case "revised_prompt":
			item.RevisedPrompt = value.Str
		case "output_format":
			item.OutputFormat = value.Str
		case "background":
			item.Background = value.Str
		case "size":
			item.Size = value.Str
		case "quality":
			item.Quality = value.Str
		case "usage":
			item.Usage = json.RawMessage(value.Raw)
		}
		return true
	})
	return item
}

func imageStreamItemKey(item toimages.ImageItem) string {
	if item.ID != "" {
		// gjson 的小字段可能是大事件字符串的子串，克隆 ID 后才能及时释放整张图片。
		return "id:" + strings.Clone(item.ID)
	}
	// 缺少 ID 的兼容上游按图片原始 JSON 计算摘要，不把大图片字符串当 map 键。
	digest := sha256.New()
	bufPtr := utils.GetChunkBufferPtr32KB()
	defer utils.PutChunkBufferPtr32KB(bufPtr)
	buffer := bufPtr[:]
	remaining := item.ResultJSON
	for len(remaining) > 0 {
		n := copy(buffer, remaining)
		digest.Write(buffer[:n]) // hash.Hash.Write 按契约不会返回错误。
		remaining = remaining[n:]
	}
	return "sha256:" + hex.EncodeToString(digest.Sum(nil))
}

func responsesImageStreamMetadata(raw gjson.Result) (int64, *types.Usage, gjson.Result, error) {
	if !raw.IsObject() {
		return 0, nil, gjson.Result{}, fmt.Errorf("%w：Responses 完成事件缺少 response 对象", codec.ErrInvalidEvent)
	}
	var created int64
	var usage *types.Usage
	var output gjson.Result
	var status string
	var failure, usageErr error
	raw.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "created_at":
			created = value.Int()
		case "status":
			status = value.Str
		case "error":
			if value.Type != gjson.Null {
				failure = &codec.StreamEventError{Payload: strings.Clone(value.Raw), Err: toimages.ResponseError(json.RawMessage(value.Raw))}
			}
		case "usage":
			usage, usageErr = responsesImageUsage(json.RawMessage(value.Raw))
		case "output":
			output = value
		}
		return true
	})
	// 同一事件里的状态和用量不能随字段顺序覆盖明确的失败原因。
	if failure == nil && status != "" && status != "completed" {
		failure = fmt.Errorf("%w：Responses 图片请求未完成，状态为 %s", codec.ErrIncompleteResponse, status)
	}
	if failure != nil {
		return created, usage, output, errors.Join(failure, usageErr)
	}
	if usageErr != nil {
		return created, nil, output, fmt.Errorf("%w：解析 Responses 图片用量失败: %w", codec.ErrInvalidEvent, usageErr)
	}
	return created, usage, output, nil
}
