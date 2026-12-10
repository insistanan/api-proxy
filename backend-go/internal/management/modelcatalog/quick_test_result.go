package modelcatalog

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"
)

var candyAnswerPattern = regexp.MustCompile(`(?:答案|结论)\s*(?:是|为)?\s*[:：]?\s*\**\s*(\d+)`)

func (w *QuickTestWriter) Finish() (QuickTestResult, error) {
	result := w.snapshot()
	now := time.Now()
	result.Telemetry.TotalMs = float64(now.Sub(w.started).Microseconds()) / 1000
	if !w.firstText.IsZero() {
		ttft := float64(w.firstText.Sub(w.started).Microseconds()) / 1000
		result.Telemetry.TTFTMs = &ttft
	}
	if w.err != nil {
		return result, w.err
	}
	if w.status < 200 || w.status >= 300 {
		return result, fmt.Errorf("测试请求返回 HTTP %d: %s", w.status, string(w.raw.Bytes()[:min(w.raw.Len(), 2000)]))
	}
	if w.protocol == "images" || w.protocol == "embeddings" || w.protocol == "decisions" {
		result.Raw = append(json.RawMessage(nil), w.raw.Bytes()...)
		result.Status, result.Detail = "passed", "测试完成"
		err := validateSpecialResult(w.protocol, w.input.Body, result.Raw)
		result.Telemetry.TotalMs = float64(time.Since(w.started).Microseconds()) / 1000
		return result, err
	}
	if w.buffer != "" || w.data != "" || !w.complete || w.protocol == "messages" && !w.messageStop {
		return result, fmt.Errorf("响应缺少正常结束标记，已接收内容仅作为草稿")
	}
	if len(result.Calls) > 0 && w.input.Kind != "tools" {
		return result, fmt.Errorf("模型返回了工具调用而非作答")
	}
	if result.Text == "" && len(result.Calls) == 0 {
		return result, fmt.Errorf("模型没有返回任何文本或工具调用")
	}
	result.Telemetry.TotalMs = float64(now.Sub(w.started).Microseconds()) / 1000
	if !w.firstText.IsZero() {
		ttft := float64(w.firstText.Sub(w.started).Microseconds()) / 1000
		result.Telemetry.TTFTMs = &ttft
		generation := now.Sub(w.firstText).Seconds()
		usage := result.Telemetry
		if usage.OutputTokens != nil && (result.Thinking == "" || usage.ReasoningTokens != nil || w.protocol == "gemini") {
			textTokens := *usage.OutputTokens
			if usage.ReasoningTokens != nil && w.protocol != "gemini" {
				textTokens -= *usage.ReasoningTokens
			}
			if generation >= .05 && textTokens > 0 {
				speed := float64(textTokens) / generation
				usage.TokensPerSecond = &speed
			}
		}
	}
	result.Status, result.Detail = evaluateQuickTest(w.input, result)
	return result, nil
}

func evaluateQuickTest(input QuickTestInput, result QuickTestResult) (string, string) {
	if input.Kind == "message" || input.Kind == "speed" {
		return "passed", "测试完成"
	}
	if input.Kind == "tools" {
		if len(result.Calls) != 1 || result.Calls[0].Name != input.ToolName {
			return "failed", "工具名或调用数量不符合要求"
		}
		var actual, expected any
		if json.Unmarshal([]byte(result.Calls[0].Arguments), &actual) != nil || json.Unmarshal(input.Expected, &expected) != nil {
			return "failed", "工具参数不是有效 JSON"
		}
		if !reflect.DeepEqual(actual, expected) {
			return "failed", "工具参数不符合要求"
		}
		return "passed", "工具名与参数均正确"
	}
	var expected string
	if input.Kind == "reasoning" {
		matches := candyAnswerPattern.FindAllStringSubmatch(result.Text, -1)
		if len(matches) == 0 {
			return "failed", "未识别到答案或结论后的整数"
		}
		expected = string(input.Expected)
		if matches[len(matches)-1][1] == expected {
			return "passed", "答案正确"
		}
		return "failed", "答案与参考结果不一致"
	}
	if err := json.Unmarshal(input.Expected, &expected); err != nil {
		return "failed", "缺少有效的参考答案"
	}
	if strings.TrimSpace(result.Text) != expected {
		return "failed", "答案与参考结果不一致"
	}
	if input.Kind == "vision" {
		return "passed", "正确识别了测试图片"
	}
	if strings.TrimSpace(result.Thinking) != "" || result.Telemetry.ReasoningTokens != nil && *result.Telemetry.ReasoningTokens > 0 {
		return "passed", "答案正确，且收到思考内容或思考用量"
	}
	return "unverified", "答案正确，但未收到思考内容或思考用量"
}

func validateSpecialResult(protocol string, request, raw json.RawMessage) error {
	var body, response testObject
	if err := json.Unmarshal(raw, &response); err != nil {
		return fmt.Errorf("测试响应不是有效 JSON: %w", err)
	}
	if response == nil || response["error"] != nil {
		return fmt.Errorf("上游返回错误或空结果")
	}
	if err := json.Unmarshal(request, &body); err != nil {
		return err
	}
	switch protocol {
	case "images":
		items := testList(response["data"])
		if len(items) == 0 {
			return fmt.Errorf("上游未返回图片")
		}
		for _, item := range items {
			value := testObj(item)
			if err := validateQuickTestImage(value, response); err != nil {
				return err
			}
		}
	case "embeddings":
		items := testList(response["data"])
		if len(items) == 0 || len(items) != len(testList(body["input"])) {
			return fmt.Errorf("向量数量与输入不一致")
		}
		dimension := 0
		seen := make(map[int]bool)
		for _, item := range items {
			value := testObj(item)
			index, ok := value["index"].(float64)
			vector := testList(value["embedding"])
			if !ok || index != float64(int(index)) || index < 0 || index >= float64(len(items)) || seen[int(index)] || len(vector) == 0 {
				return fmt.Errorf("向量索引或内容无效")
			}
			seen[int(index)] = true
			if dimension == 0 {
				dimension = len(vector)
			}
			if dimension != len(vector) {
				return fmt.Errorf("向量维度不一致")
			}
			for _, number := range vector {
				if _, ok := number.(float64); !ok {
					return fmt.Errorf("向量包含非数值内容")
				}
			}
		}
	case "decisions":
		answer := testObj(testObj(response["answers"])["result"])
		criteria := testObj(testObj(testObj(body["questions"])["result"])["criteria"])
		if answer["type"] != "choice" || criteria[testText(answer["choice"])] == nil {
			return fmt.Errorf("决策答案不属于给定选项")
		}
	}
	return nil
}

func validateQuickTestImage(item, response testObject) error {
	if encoded := testText(item["b64_json"]); encoded != "" {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) == 0 {
			return fmt.Errorf("上游返回的图片不是有效的 base64 数据")
		}
		format := testText(item["output_format"])
		if format == "" {
			format = testText(response["output_format"])
		}
		switch format {
		case "png", "jpeg", "jpg", "webp", "gif", "svg":
			return nil
		}
		prefix := strings.TrimSpace(string(data[:min(len(data), 512)]))
		if strings.HasPrefix(http.DetectContentType(data), "image/") || strings.HasPrefix(prefix, "<svg") || strings.HasPrefix(prefix, "<?xml") {
			return nil
		}
		return fmt.Errorf("无法识别图片格式，请让上游返回 output_format")
	}
	address, err := url.Parse(testText(item["url"]))
	if err != nil || address.Host == "" || address.Scheme != "http" && address.Scheme != "https" {
		return fmt.Errorf("图片缺少可显示的 URL 或 base64 数据")
	}
	return nil
}
