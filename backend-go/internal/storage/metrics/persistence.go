package metrics

import (
	"time"
)

// PersistentRecord 持久化记录结构
type PersistentRecord struct {
	MetricsKey          string    // hash(baseURL + apiKey + channelIndex)
	BaseURL             string    // 上游 BaseURL
	KeyMask             string    // 脱敏的 API Key
	Timestamp           time.Time // 请求时间
	Model               string    // 请求的模型名称
	Success             bool      // 是否成功
	InputTokens         int64     // 输入 Token 数
	InputTotalTokens    int64     // 包含缓存的输入总量
	OutputTokens        int64     // 输出 Token 数
	CacheCreationTokens int64     // 缓存创建 Token
	CacheReadTokens     int64     // 缓存读取 Token
	APIType             string    // "messages"、"responses"、"gemini" 或 "chat"
}
