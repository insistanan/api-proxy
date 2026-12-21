package opencodev2

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

var (
	sessionID  = regexp.MustCompile(`^ses[a-zA-Z0-9_-]{1,509}$`)
	messageID  = regexp.MustCompile(`^msg_[a-zA-Z0-9_-]{1,508}$`)
	errSession = errors.New("无法确认 OpenCode 会话、工作区或执行状态")
	errHistory = errors.New("无法确认目标输入和原生结束边界")
)

// Driver 固定一次解析时的连接。实例变化时由网关重新解析，已发出的写请求只允许对账。
type Driver struct {
	discovery *Discovery
	conn      *connection
	scope     string
	skillPath func(context.Context) ([]string, error)
	image     func(string) ([]byte, error)
}

// Resolve 的两个读取函数只在发起任务时调用，已有轮次的观察和中断不依赖安装副本。
func (d *Discovery) Resolve(ctx context.Context, skillPath func(context.Context) ([]string, error), image func(string) ([]byte, error)) (*Driver, error) {
	c, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	directory, err := filepath.EvalSymlinks(filepath.Dir(c.file))
	if err != nil {
		return nil, errRegistration
	}
	if runtime.GOOS == "windows" {
		directory = strings.ToLower(directory)
	}
	// 占用范围标识本机用户的共享服务目录。每次复用仍须核对原生会话、工作区、输入和结束边界。
	scope := fmt.Sprintf("local-%x", sha256.Sum256([]byte(c.reg.owner+"\x00"+directory)))
	return &Driver{discovery: d, conn: c, scope: scope, skillPath: skillPath, image: image}, nil
}

func (d *Driver) ID() string    { return "opencode" }
func (d *Driver) Scope() string { return d.scope }

type statusError int

func (s statusError) Error() string { return fmt.Sprintf("OpenCode 本机请求失败，HTTP %d", s) }

func rejected(stage, reason string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: stage, Reason: reason}
}

func uncertain(stage string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: stage, Reason: "OpenCode 操作结果未知，请核对原生会话"}
}

// 只向已绑定的服务发起单次请求。无重定向、无代理，不向错误或日志复制响应正文。
func (d *Driver) request(ctx context.Context, method, path string, body, result any, limit int64) error {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return errors.New("无法编码 OpenCode 请求")
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+d.conn.address+path, input)
	if err != nil || req.URL.Host != d.conn.address || !strings.HasPrefix(req.URL.Path, "/api/") {
		return errSession
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/api/session/") {
		req.Header.Set("X-OpenCode-Capabilities", "experimental-media-uri")
	}
	if d.conn.reg.Password != "" {
		req.SetBasicAuth("opencode", d.conn.reg.Password)
	}
	if err := d.discovery.check(d.conn); err != nil {
		return err
	}
	resp, err := d.conn.transport.RoundTrip(req)
	if err != nil {
		return serviceError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent && result == nil {
		return d.discovery.check(d.conn)
	}
	if resp.StatusCode != http.StatusOK || result == nil {
		return statusError(resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return errors.New("OpenCode 返回内容不完整或超出限制")
	}
	if data, ok := result.(*[]byte); ok {
		*data = raw
	} else if json.Unmarshal(raw, result) != nil {
		return errors.New("OpenCode 返回内容格式无效")
	}
	return d.discovery.check(d.conn)
}

type modelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant,omitempty"`
}

func (m modelRef) name() string { return m.ProviderID + "/" + m.ID }

func (m modelRef) level() string {
	if m.Variant == "" {
		return "default"
	}
	return m.Variant
}

func (m modelRef) same(other modelRef) bool {
	return m.ID == other.ID && m.ProviderID == other.ProviderID && m.level() == other.level()
}

type location struct {
	Directory string `json:"directory"`
}

type sessionInfo struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectID"`
	Location  location  `json:"location"`
	Model     modelRef  `json:"model"`
	Revert    *struct{} `json:"revert"`
	Time      struct {
		Created  int64  `json:"created"`
		Updated  int64  `json:"updated"`
		Busy     *int64 `json:"busy"`
		Idle     *int64 `json:"idle"`
		Archived *int64 `json:"archived"`
	} `json:"time"`
}

func sameDirectory(a, b string) bool {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func (s sessionInfo) valid(id, workspace string) bool {
	return sessionID.MatchString(id) && s.ID == id && s.ProjectID != "" && sameDirectory(s.Location.Directory, workspace) &&
		s.Time.Created > 0 && s.Time.Updated >= s.Time.Created && s.Time.Archived == nil && s.Revert == nil &&
		s.Model.ID != "" && s.Model.ProviderID != "" && !strings.Contains(s.Model.ProviderID, "/")
}

func (d *Driver) session(ctx context.Context, id, workspace string) (sessionInfo, error) {
	var response struct {
		Data sessionInfo `json:"data"`
	}
	if !sessionID.MatchString(id) {
		return sessionInfo{}, errSession
	}
	if err := d.request(ctx, http.MethodGet, "/api/session/"+id, nil, &response, 1<<20); err != nil {
		return sessionInfo{}, err
	}
	if !response.Data.valid(id, workspace) {
		return sessionInfo{}, errSession
	}
	return response.Data, nil
}
