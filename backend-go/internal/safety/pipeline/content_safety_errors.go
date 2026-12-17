package pipeline

import (
	"errors"
	"fmt"

	"insistanan/api-proxy/internal/safety/sensitive"
)

// ContentSafetyError 是请求前内容安全 Hook 的可识别错误。
type ContentSafetyError struct {
	BlockType string
	RuleName  string
	Snippet   string
	// Command 是危险命令命中时的完整命令（拦截记录展示与名单操作用；
	// 非命令类拦截为空）。与 Snippet 中的嵌入展示互补，结构化字段。
	Command     string
	CommandHash string
	// MaskRef 是拦截原文在独立加密审计表（或既有脱敏映射表）中的引用标识，
	// 仅供管理台按需解密查看，不返回给代理客户端。
	MaskRef          string
	MaskRefTruncated bool
	ConfigMode       string
	Stage            string
	AIReview         *sensitive.CommandAIReview
	audited          bool
}

// ContentSafetyHookError 表示内容安全基础设施自身失败，而不是策略命中。
// 上游故障统计必须把它视为本地中性错误，不能降级渠道或 API Key。
type ContentSafetyHookError struct {
	Err error
}

func (e *ContentSafetyHookError) Error() string {
	return fmt.Sprintf("内容安全检查失败: %v", e.Err)
}

func (e *ContentSafetyHookError) Unwrap() error {
	return e.Err
}

func wrapContentSafetyHookError(err error) error {
	if err == nil {
		return nil
	}
	var safetyErr *ContentSafetyError
	if errors.As(err, &safetyErr) {
		return err
	}
	var hookErr *ContentSafetyHookError
	if errors.As(err, &hookErr) {
		return err
	}
	return &ContentSafetyHookError{Err: err}
}

// ContentSafetyErrorFrom 从错误链中提取内容安全拦截错误；不存在时返回 nil。
func ContentSafetyErrorFrom(err error) *ContentSafetyError {
	var target *ContentSafetyError
	if errors.As(err, &target) {
		return target
	}
	return nil
}

func ContentSafetyHookErrorFrom(err error) *ContentSafetyHookError {
	var target *ContentSafetyHookError
	if errors.As(err, &target) {
		return target
	}
	return nil
}

func (e *ContentSafetyError) Error() string {
	if e == nil {
		return "内容安全检查失败"
	}
	if e.RuleName == "" {
		return fmt.Sprintf("请求被内容安全策略拦截 (%s)", e.BlockType)
	}
	return fmt.Sprintf("请求被内容安全策略拦截 (%s: %s)", e.BlockType, e.RuleName)
}

// Code 返回稳定的客户端错误码，协议适配层可据此生成各自格式的响应。
func (e *ContentSafetyError) Code() string {
	if e != nil {
		switch e.BlockType {
		case sensitive.BlockTypeSensitiveWord:
			return "SENSITIVE_WORD_BLOCKED"
		case sensitive.BlockTypeSensitiveInfo:
			return "SENSITIVE_INFORMATION_BLOCKED"
		case sensitive.BlockTypeDangerousCmd, sensitive.BlockTypeDangerousCmdAI:
			return "DANGEROUS_COMMAND_BLOCKED"
		case sensitive.BlockTypeCredential:
			return "CREDENTIAL_BLOCKED"
		}
	}
	return "CONTENT_SAFETY_BLOCKED"
}
