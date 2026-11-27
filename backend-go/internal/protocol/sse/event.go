// Package sse 提供结构化的 SSE 事件中间表示：转换器与 provider 产出带类型的
// Event（SSE 名称 + 载荷），统一在此编码为线上格式，替代各处手工拼接
// "event: ...\ndata: ...\n\n" 字符串与 sjson 模板。协议差异留在载荷类型上，
// 编码细节只有这一处。
package sse

import (
	"encoding/json"
	"fmt"
)

// Event 是一个结构化 SSE 事件。Payload 为类型化结构体（见 responses_events.go）
// 或 map[string]any（字段集合动态的信封），由 Encode 统一 json.Marshal。
type Event struct {
	Name    string
	Payload any
}

// Encode 编码为 SSE 线上格式（含尾部空行）。载荷只包含 JSON 可序列化的结构体
// 与 map，Marshal 失败只能是代码缺陷：显式 panic 终止，绝不向客户端下发残缺事件。
func (e Event) Encode() string {
	data, err := json.Marshal(e.Payload)
	if err != nil {
		panic(fmt.Sprintf("SSE 事件 %s 载荷编码失败: %v", e.Name, err))
	}
	return "event: " + e.Name + "\ndata: " + string(data) + "\n\n"
}

// EncodeAll 批量编码事件序列；输入为空时返回 nil。
func EncodeAll(events []Event) []string {
	if len(events) == 0 {
		return nil
	}
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Encode())
	}
	return out
}
