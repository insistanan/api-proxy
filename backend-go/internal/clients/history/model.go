// Package history 查询本机 Agent 历史，并提供带预览的会话删除；不参与网关用量账本。
package history

import "time"

type Session struct {
	Key          string `json:"key"`
	Agent        string `json:"agent"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	Project      string `json:"project"`
	Summary      string `json:"summary"`
	Updated      int64  `json:"updated"`
	Source       string `json:"source"`
	Resume       string `json:"resume,omitempty"`
	ResumeReason string `json:"resumeReason,omitempty"`
	Subagent     bool   `json:"subagent,omitempty"`
	root         string
	schema       string
	fingerprint  string
	sourceTitle  string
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

type ListPage struct {
	Sessions []Session      `json:"sessions"`
	Sources  []SourceStatus `json:"sources"`
	Counts   map[string]int `json:"counts"`
	Projects map[string]int `json:"projects"`
	Total    int            `json:"total"`
	Offset   int            `json:"offset"`
	Limit    int            `json:"limit"`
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
	Time  int64  `json:"time,omitempty"`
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
	session    Session
	revision   string
	messages   []Message
	turns      []Turn
	notices    []string
	bytes      int
	lastAccess time.Time
}
