// Package opencodev2 负责 OpenCode V2 本机服务协议，不持有编排业务状态。
package opencodev2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 对照 @opencode/client 的 service.ts 和 service-probe.ts。只发现运行中的本机服务。
type registration struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	PID      int64  `json:"pid"`
	URL      string `json:"url"`
	Password string `json:"password"`
	owner    string
}

type serverInfo struct {
	Version string `json:"version"`
	PID     int64  `json:"pid"`
}

var (
	errRegistration = errors.New("OpenCode 本机服务登记无效，请核对服务状态与访问权限")
	errChanged      = errors.New("OpenCode 服务实例已变化，请重新核对原生会话")
	errIdentity     = errors.New("无法确认 OpenCode V2 本机服务身份")
)

func registrationFile() (string, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		state = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(state) || strings.HasPrefix(filepath.VolumeName(state), `\\`) {
		return "", errRegistration
	}
	return filepath.Join(state, "opencode", "service.json"), nil
}

func readRegistration(file string) (registration, error) {
	stat, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return registration{}, errors.New("未发现 OpenCode 本机服务，请先启动客户端")
	}
	if err != nil || !stat.Mode().IsRegular() {
		return registration{}, errRegistration
	}
	f, err := os.Open(file)
	if err != nil {
		return registration{}, errRegistration
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(stat, opened) {
		return registration{}, errChanged
	}
	owner, err := registrationOwner(f)
	if err != nil || owner == "" {
		return registration{}, errRegistration
	}
	reg := registration{owner: owner}
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &reg) != nil || reg.PID <= 0 {
		return registration{}, errRegistration
	}
	return reg, nil
}

// 注册地址只允许本机 HTTP 根地址。localhost 固定拨回环，不经过代理和 DNS。
func localAddress(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") ||
		u.RawPath != "" || strings.ContainsAny(raw, "?#") {
		return "", errRegistration
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return "", errRegistration
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.IsLoopback() || addr.Zone() != "" {
		return "", errRegistration
	}
	return netip.AddrPortFrom(addr, uint16(port)).String(), nil
}

// Discovery 按完整登记内容复用连接池。实例 ID 只标识当前进程，不用作跨重启的会话键。
type Discovery struct {
	mu      sync.Mutex
	current *connection
	closed  bool
}

type connection struct {
	file      string
	reg       registration
	address   string
	transport *http.Transport
}

func (d *Discovery) connect(ctx context.Context) (*connection, error) {
	file, err := registrationFile()
	if err != nil {
		return nil, err
	}
	c, err := d.pool(file)
	if err != nil {
		return nil, err
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := c.infoRequest(probe)
	if err != nil {
		return nil, err
	}
	resp, err := c.transport.RoundTrip(req)
	if err != nil {
		return nil, serviceError(ctx, err)
	}
	if err := c.checkInfo(resp); err != nil {
		return nil, err
	}
	if err := d.check(c); err != nil {
		return nil, err
	}
	return c, nil
}

func (d *Discovery) pool(file string) (*connection, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errors.New("OpenCode 本机连接已关闭")
	}
	reg, err := readRegistration(file)
	if c := d.current; c != nil {
		if err == nil && c.file == file && c.reg == reg {
			return c, nil
		}
		c.transport.CloseIdleConnections()
		d.current = nil
	}
	if err != nil {
		return nil, err
	}
	address, err := localAddress(reg.URL)
	if err != nil {
		return nil, err
	}
	c := &connection{file: file, reg: reg, address: address}
	c.transport = &http.Transport{
		DialContext: c.dialVerified, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second, MaxResponseHeaderBytes: 64 << 10,
	}
	d.current = c
	return c, nil
}

func (d *Discovery) check(c *connection) error {
	file, err := registrationFile()
	if err != nil {
		return err
	}
	current, err := d.pool(file)
	if err != nil {
		return err
	}
	if current != c {
		return errChanged
	}
	return nil
}

// Close 由网关在工作线程退出后调用，不改变原生服务生命周期。
func (d *Discovery) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.current != nil {
		d.current.transport.CloseIdleConnections()
		d.current = nil
	}
	return nil
}

func (c *connection) infoRequest(ctx context.Context) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.address+"/api/info", nil)
	if err != nil {
		return nil, errRegistration
	}
	if c.reg.Password != "" {
		req.SetBasicAuth("opencode", c.reg.Password)
	}
	return req, nil
}

func (c *connection) checkInfo(resp *http.Response) error {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenCode 本机服务未就绪，HTTP %d", resp.StatusCode)
	}
	var info serverInfo
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &info) != nil || info.PID != c.reg.PID ||
		!strings.HasPrefix(info.Version, "2.") || (c.reg.Version != "" && c.reg.Version != info.Version) {
		return errIdentity
	}
	return nil
}

func serviceError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errChanged) || errors.Is(err, errIdentity) || errors.Is(err, errRegistration) {
		return err
	}
	return errors.New("OpenCode 本机服务连接失败，请核对服务状态")
}
