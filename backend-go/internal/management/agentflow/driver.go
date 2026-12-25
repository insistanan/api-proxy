package agentflow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// DriverResolver 不依赖 Skill 安装状态；观察和中断已有轮次时也要核对原生实例。
type DriverResolver func(context.Context, string) (AgentDriver, error)

func validIdentity(id string) bool {
	return id != "" && id == strings.TrimSpace(id) && len(id) <= 512 && !strings.ContainsAny(id, "\r\n\x00")
}

func (s *Store) driver(ctx context.Context, client, scope string) (AgentDriver, error) {
	if s.resolve == nil {
		return nil, fmt.Errorf("受管执行驱动不可用")
	}
	driver, err := s.resolve(ctx, client)
	if err != nil {
		return nil, err
	}
	if driver == nil || driver.ID() != client || !validIdentity(driver.Scope()) || (scope != "" && driver.Scope() != scope) {
		return nil, fmt.Errorf("受管客户端或实例范围不符，请核对原生会话")
	}
	return driver, nil
}

var (
	openCodeSession = regexp.MustCompile(`^ses_[a-zA-Z0-9_-]+$`)
	piSession       = regexp.MustCompile(`^pi_[a-zA-Z0-9_-]+$`)
	uuidSession     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// takeoverCommand 仅返回可复制的原生接管命令，不在网关执行。
func takeoverCommand(client, session string) string {
	switch client {
	case "opencode":
		if openCodeSession.MatchString(session) {
			return "opencode -s " + session
		}
	case "pi":
		if piSession.MatchString(session) {
			return "pi --session " + session
		}
	case "codex":
		if uuidSession.MatchString(session) {
			return "codex resume " + session
		}
	case "claude":
		if uuidSession.MatchString(session) {
			return "claude --resume " + session
		}
	}
	return ""
}

func driverReason(err error, operation string) (DriverErrorKind, string) {
	var failure *DriverError
	if errors.As(err, &failure) && failure.Reason != "" {
		return driverErrorKind(err), failure.Reason
	}
	return driverErrorKind(err), operation + "，请核对原生客户端"
}

// FirstNonEmpty 返回首个去除首尾空白后非空的字符串。
func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if text := strings.TrimSpace(value); text != "" {
			return text
		}
	}
	return ""
}

// SplitModel 按 provider/model 拆分模型标识，两侧均去除首尾空白且不能为空。
func SplitModel(raw string) (provider, model string, ok bool) {
	provider, model, ok = strings.Cut(strings.TrimSpace(raw), "/")
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if !ok || provider == "" || model == "" {
		return "", "", false
	}
	return provider, model, true
}
