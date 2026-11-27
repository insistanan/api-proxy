// Responses SSE 事件的类型化载荷。所有字段带 json tag，唯一编码出口是
// Event.Encode；字段顺序即 JSON 字段顺序（与原 sjson 模板顺序一致），
// omitempty 表达可选字段。上游各协议 → Responses 的流式转换共用这组类型。
package sse

// ResponsesLifecycle 是 response.created / response.in_progress /
// response.completed / response.incomplete / response.failed 的载荷。
// response 信封的字段集合因协议路径而异（回显的请求字段、output、usage、
// incomplete_details 等），保持 map 由调用方按需组装。
type ResponsesLifecycle struct {
	Type           string         `json:"type"`
	SequenceNumber int            `json:"sequence_number"`
	Response       map[string]any `json:"response"`
}

// ResponsesOutputItemAdded / ResponsesOutputItemDone 标记一个输出 item 的
// 开始与定稿。item 的形态因条目类型（message / reasoning / function_call /
// custom_tool_call / tool_search_call）而异，保持 any。
type ResponsesOutputItemAdded struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	OutputIndex    int    `json:"output_index"`
	Item           any    `json:"item"`
}

type ResponsesOutputItemDone struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	OutputIndex    int    `json:"output_index"`
	Item           any    `json:"item"`
}

// ResponsesTextDelta / ResponsesTextDone 是 message item 正文文本的增量与定稿。
// Chat 上游路径恒带空 logprobs 数组，其余路径不带（omitempty）。
type ResponsesTextDelta struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	ContentIndex   int    `json:"content_index"`
	Delta          string `json:"delta"`
	Logprobs       []any  `json:"logprobs,omitempty"`
}

type ResponsesTextDone struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	ContentIndex   int    `json:"content_index"`
	Text           string `json:"text"`
	Logprobs       []any  `json:"logprobs,omitempty"`
}

// ResponsesReasoningTextDelta / ResponsesReasoningTextDone 是 reasoning item
// 摘要文本的增量与定稿（summary_index 恒为 0：单摘要）。
type ResponsesReasoningTextDelta struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	SummaryIndex   int    `json:"summary_index"`
	Delta          string `json:"delta"`
}

type ResponsesReasoningTextDone struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	SummaryIndex   int    `json:"summary_index"`
	Text           string `json:"text"`
}

// ResponsesReasoningPartAdded / ResponsesReasoningPartDone 标记摘要 part 的
// 开始与定稿（Chat 上游路径使用）。
type ResponsesReasoningPartAdded struct {
	Type           string      `json:"type"`
	SequenceNumber int         `json:"sequence_number"`
	ItemID         string      `json:"item_id"`
	OutputIndex    int         `json:"output_index"`
	SummaryIndex   int         `json:"summary_index"`
	Part           SummaryPart `json:"part"`
}

type ResponsesReasoningPartDone struct {
	Type           string      `json:"type"`
	SequenceNumber int         `json:"sequence_number"`
	ItemID         string      `json:"item_id"`
	OutputIndex    int         `json:"output_index"`
	SummaryIndex   int         `json:"summary_index"`
	Part           SummaryPart `json:"part"`
}

// SummaryPart 是 reasoning 摘要 part（type 恒为 summary_text）。
type SummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ResponsesContentPartAdded / ResponsesContentPartDone 标记 message 内容 part
// 的开始与定稿（Chat 上游路径使用）。
type ResponsesContentPartAdded struct {
	Type           string         `json:"type"`
	SequenceNumber int            `json:"sequence_number"`
	ItemID         string         `json:"item_id"`
	OutputIndex    int            `json:"output_index"`
	ContentIndex   int            `json:"content_index"`
	Part           OutputTextPart `json:"part"`
}

type ResponsesContentPartDone struct {
	Type           string         `json:"type"`
	SequenceNumber int            `json:"sequence_number"`
	ItemID         string         `json:"item_id"`
	OutputIndex    int            `json:"output_index"`
	ContentIndex   int            `json:"content_index"`
	Part           OutputTextPart `json:"part"`
}

// OutputTextPart 是 message 的正文 part。
type OutputTextPart struct {
	Type        string `json:"type"`
	Annotations []any  `json:"annotations"`
	Logprobs    []any  `json:"logprobs"`
	Text        string `json:"text"`
}

// ResponsesFunctionCallArgsDelta / ResponsesFunctionCallArgsDone 是
// function_call item 参数的增量与定稿。name 仅 Chat 上游路径携带（omitempty）。
type ResponsesFunctionCallArgsDelta struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	Delta          string `json:"delta"`
}

type ResponsesFunctionCallArgsDone struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	Name           string `json:"name,omitempty"`
	OutputIndex    int    `json:"output_index"`
	Arguments      string `json:"arguments"`
}

// ResponsesCustomToolCallInputDelta / ResponsesCustomToolCallInputDone 是
// custom_tool_call 自由文本输入的增量与定稿。input 语义上是 string，
// 但历史 item 的 content 可能携带其他 JSON 形态，保持 any 原样透传。
type ResponsesCustomToolCallInputDelta struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	Delta          any    `json:"delta"`
}

type ResponsesCustomToolCallInputDone struct {
	Type           string `json:"type"`
	SequenceNumber int    `json:"sequence_number"`
	ItemID         string `json:"item_id"`
	OutputIndex    int    `json:"output_index"`
	Input          any    `json:"input"`
}
