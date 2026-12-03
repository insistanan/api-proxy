// Package plugins 适配各客户端的原生插件管理，不执行插件自身的入口代码。
package plugins

type Entry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Description   string `json:"description"`
	Marketplace   string `json:"marketplace"`
	Distribution  string `json:"distribution,omitempty"`
	Scope         string `json:"scope"`
	Installed     bool   `json:"installed"`
	Enabled       bool   `json:"enabled"`
	Manageable    bool   `json:"manageable"`
	Installable   bool   `json:"installable"`
	Removable     bool   `json:"removable"`
	Updateable    bool   `json:"updateable"`
	Reason        string `json:"reason,omitempty"`
	Revision      string `json:"revision,omitempty"`
	Target        string `json:"-"`
	Compatibility string `json:"compatibility,omitempty"`
}

type Market struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	Removable bool   `json:"removable"`
	Bundled   bool   `json:"bundled,omitempty"`
}

type Listing struct {
	Installed []Entry        `json:"installed"`
	Available []Entry        `json:"available"`
	Markets   []Market       `json:"markets"`
	Profiles  []string       `json:"profiles"`
	Profile   string         `json:"profile"`
	Notices   []string       `json:"notices"`
	Revision  string         `json:"revision"`
	Runtime   *RuntimeStatus `json:"runtime,omitempty"`
	Discovery *Discovery     `json:"discovery,omitempty"`
}

type Discovery struct {
	Query  string `json:"query"`
	Offset int    `json:"offset"`
	Total  int    `json:"total"`
}

type Action struct {
	Agent     string `json:"agent"`
	Profile   string `json:"profile"`
	Operation string `json:"operation"`
	ID        string `json:"id"`
	Revision  string `json:"revision"`
	Enabled   bool   `json:"enabled"`
	Runtime   bool   `json:"runtime"`
	Version   string `json:"version,omitempty"`
}

type Outcome struct {
	Message         string `json:"message"`
	Committed       bool   `json:"committed"`
	Application     string `json:"application,omitempty"`
	NativeRequestID string `json:"nativeRequestId,omitempty"`
}
