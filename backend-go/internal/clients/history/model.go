// Package history 只读查询本机 Agent 历史，不参与网关会话或用量账本。
package history

type Session struct {
	Key         string `json:"key"`
	Agent       string `json:"agent"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Project     string `json:"project"`
	Summary     string `json:"summary"`
	Updated     int64  `json:"updated"`
	Source      string `json:"source"`
	Resume      string `json:"resume,omitempty"`
	root        string
	schema      string
	fingerprint string
}

type SourceStatus struct {
	Agent      string   `json:"agent"`
	Path       string   `json:"path"`
	Exists     bool     `json:"exists"`
	Errors     []string `json:"errors"`
	ErrorCount int      `json:"errorCount"`
}

type Listing struct {
	Sessions []Session      `json:"sessions"`
	Sources  []SourceStatus `json:"sources"`
}

type Block struct {
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	Name      string `json:"name,omitempty"`
	CallID    string `json:"callId,omitempty"`
	Error     bool   `json:"error,omitempty"`
	More      bool   `json:"more,omitempty"`
	MediaType string `json:"mediaType,omitempty"`
}

type Message struct {
	ID     string             `json:"id"`
	Role   string             `json:"role"`
	Time   int64              `json:"time,omitempty"`
	Model  string             `json:"model,omitempty"`
	Usage  map[string]float64 `json:"usage,omitempty"`
	Blocks []Block            `json:"blocks"`
}

type Turn struct {
	Index int    `json:"index"`
	Title string `json:"title"`
}

type Page struct {
	Session  Session   `json:"session"`
	Revision string    `json:"revision"`
	Messages []Message `json:"messages"`
	Turns    []Turn    `json:"turns"`
	Offset   int       `json:"offset"`
	Total    int       `json:"total"`
	Notices  []string  `json:"notices"`
}

type transcript struct {
	session  Session
	revision string
	messages []Message
	turns    []Turn
	notices  []string
	bytes    int
}
