package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/clients/agentpaths"
)

const outputLimit = 8 << 20

type limitedOutput struct {
	mu       sync.Mutex
	data     []byte
	overflow bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	length := len(p)
	remaining := outputLimit - len(b.data)
	if length > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	b.data = append(b.data, p...)
	return length, nil
}

// 只允许数据参数进入 Windows npm shim；拒绝 cmd 元字符和环境展开。
var commandArgument = regexp.MustCompile(`^[\p{L}\p{N}_@./:\\=+,%#?~&\- ]+$`)

func run(ctx context.Context, agent string, args ...string) (string, error) {
	if agent != "claude" && agent != "codex" && agent != "pi" && agent != "dsh" {
		return "", fmt.Errorf("不支持的插件客户端")
	}
	executable, err := exec.LookPath(agent)
	if err != nil {
		return "", fmt.Errorf("找不到 %s CLI，请先在后端所在机器安装: %w", agent, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	if extension := strings.ToLower(filepath.Ext(executable)); extension == ".cmd" || extension == ".bat" {
		for _, argument := range append([]string{executable}, args...) {
			if !commandArgument.MatchString(argument) || strings.ContainsAny(argument, "%\r\n") {
				return "", fmt.Errorf("此参数无法安全传给 Windows CLI: %s", argument)
			}
		}
		command = exec.CommandContext(ctx, "cmd.exe", append([]string{"/d", "/s", "/c", executable}, args...)...)
	}
	command.WaitDelay = 3 * time.Second
	command.Env = append(os.Environ(), "NO_COLOR=1", "FORCE_COLOR=0", "CI=1")
	root, err := agentpaths.Root(agent)
	if err != nil {
		return "", err
	}
	// CLI 读取与页面使用同一个实例，并避开启动网关时的项目配置。
	environmentName := map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "pi": "PI_CODING_AGENT_DIR", "dsh": "DSH_HOME"}[agent]
	command.Env = append(command.Env, environmentName+"="+root)
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	command.Dir = home
	stdout, stderr := &limitedOutput{}, &limitedOutput{}
	command.Stdout, command.Stderr = stdout, stderr
	err = runProcess(ctx, command)
	if ctx.Err() != nil {
		return "", fmt.Errorf("插件操作超时或已取消，可能已部分生效，请刷新核对: %w", ctx.Err())
	}
	if stdout.overflow || stderr.overflow {
		return "", fmt.Errorf("CLI 输出超过 8 MiB，请在终端核对操作结果")
	}
	if err != nil {
		return "", fmt.Errorf("%s 操作失败: %s: %w", agent, strings.TrimSpace(string(stderr.data)+"\n"+string(stdout.data)), err)
	}
	return string(stdout.data), nil
}

func runJSON(ctx context.Context, agent string, args ...string) (json.RawMessage, error) {
	output, err := run(ctx, agent, args...)
	if err != nil {
		return nil, err
	}
	if !json.Valid([]byte(output)) {
		return nil, fmt.Errorf("%s CLI 返回非 JSON 内容，请检查客户端版本", agent)
	}
	return json.RawMessage(output), nil
}

func runAction(ctx context.Context, agent, message string, args ...string) (Outcome, error) {
	output, err := run(ctx, agent, args...)
	if err != nil {
		return Outcome{Committed: true}, err
	}
	return Outcome{Message: message + shortOutput(output), Committed: true}, nil
}

func actionJSON(ctx context.Context, agent string, args ...string) (string, error) {
	raw, err := runJSON(ctx, agent, args...)
	if err != nil {
		return "", err
	}
	return parseActionJSON(raw)
}

func parseActionJSON(raw json.RawMessage) (string, error) {
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("CLI 操作结果格式无效: %w", err)
	}
	if value == nil {
		return "", fmt.Errorf("CLI 操作结果必须为对象")
	}
	if success, exists := value["success"]; exists && string(success) == "false" {
		return "", fmt.Errorf("CLI 操作失败: %s", raw)
	}
	if outcome, exists := value["outcome"]; exists && string(outcome) != "\"ok\"" {
		return "", fmt.Errorf("CLI 未完成操作: %s", raw)
	}
	if failure, exists := value["error"]; exists && string(failure) != "null" && string(failure) != "\"\"" {
		return "", fmt.Errorf("CLI 操作失败: %s", raw)
	}
	return string(raw), nil
}
