package agentflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// DriverResolver 每次派发前重新核对客户端和 Skill，而非信任画布保存时的检测结果。
type DriverResolver func(context.Context, string) (AgentDriver, error)

type skillDriver struct {
	client  string
	scripts []string
	python  []string
}

var openCodeSession = regexp.MustCompile(`^ses_[a-zA-Z0-9_-]+$`)

// 接管命令仅供复制，不在网关执行。
func takeoverCommand(client, session string) string {
	if client == "opencode" && openCodeSession.MatchString(session) {
		return "opencode -s " + session
	}
	return ""
}

// CheckSkillDriver 在探测安装副本前区分缺少驱动与缺少 Skill。
func CheckSkillDriver(client string) error {
	if client != "opencode" {
		return errors.New("暂无受管执行驱动")
	}
	return nil
}

// NewSkillDriver 使用网关刚核验的副本启动监督脚本。
func NewSkillDriver(ctx context.Context, client string, scripts []string) (AgentDriver, error) {
	if err := CheckSkillDriver(client); err != nil {
		return nil, err
	}
	if len(scripts) == 0 {
		return nil, errors.New("未找到已启用的编排 Skill")
	}
	if _, err := exec.LookPath(client); err != nil {
		return nil, errors.New("未找到客户端命令")
	}
	python, err := skillPython(ctx)
	if err != nil {
		return nil, err
	}
	return &skillDriver{client: client, scripts: scripts, python: python}, nil
}

func skillPython(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, args := range [][]string{{"py", "-3"}, {"python3"}, {"python"}} {
		path, err := exec.LookPath(args[0])
		if err != nil || strings.Contains(strings.ToLower(path), `\microsoft\windowsapps\python`) {
			continue
		}
		args[0] = path
		probe := exec.CommandContext(ctx, path, append(args[1:], "-I", "-B", "-c", "import sqlite3,sys;sys.exit(sys.version_info < (3,10))")...)
		hideWindow(probe)
		if err := probe.Run(); err == nil {
			return args, nil
		}
	}
	return nil, errors.New("需要 Python 3.10 或更高版本，并包含 sqlite3")
}

func (d *skillDriver) ID() string { return d.client }
func (d *skillDriver) Accepts(script string) bool {
	candidate, err := os.Stat(script)
	if err != nil {
		return false
	}
	for _, path := range d.scripts {
		if installed, err := os.Stat(path); err == nil && os.SameFile(installed, candidate) {
			return true
		}
	}
	return false
}
func (d *skillDriver) Start(ctx context.Context, r TurnRequest) error {
	return d.invoke(ctx, "start-turn", r)
}
func (d *skillDriver) Resume(ctx context.Context, r TurnRequest) error {
	return d.invoke(ctx, "resume-turn", r)
}
func (d *skillDriver) Cancel(ctx context.Context, r TurnRequest) error {
	return d.invoke(ctx, "interrupt", r)
}
func (d *skillDriver) Observe(ctx context.Context, r TurnRequest) error {
	return d.invoke(ctx, "observe", r)
}

func (d *skillDriver) invoke(ctx context.Context, action string, request TurnRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		TurnRequest
		SkillScripts []string `json:"skillScripts"`
	}{request, d.scripts})
	if err != nil {
		return err
	}
	// 不绑定 HTTP 或网关生命周期。即使网关退出，监督脚本仍可将结果提交到本机库。
	cmd := exec.Command(d.python[0], append(d.python[1:], "-I", "-B", "-X", "utf8", d.scripts[0], action)...)
	hideWindow(cmd)
	cmd.Stdin = bytes.NewReader(raw)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动对话监督脚本: %w", err)
	}
	// 停机只释放网关侧的等待，不向原生会话或监督进程发送终止信号。
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("对话监督脚本未正常结束: %w", err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
