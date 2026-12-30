package codexrpc

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

type commandApprovalParams struct {
	ThreadID               string `json:"threadId"`
	CWD                    string `json:"cwd"`
	Kind                   string `json:"kind"`
	Command                string `json:"command"`
	NetworkApprovalContext any    `json:"networkApprovalContext"`
	CommandActions         []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	} `json:"commandActions"`
}

var allowedFlowActions = map[string]bool{
	"connect":  true,
	"history":  true,
	"context":  true,
	"append":   true,
	"progress": true,
	"decision": true,
	"finish":   true,
	"fail":     true,
}

func (d *Driver) noteDeniedRequest(params json.RawMessage) {
	var req struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	if json.Unmarshal(params, &req) != nil || req.ThreadID == "" {
		return
	}
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	if thread := d.threads[req.ThreadID]; thread != nil {
		if turn := thread.findTurnLocked(req.TurnID); turn != nil && !turn.Ended {
			turn.Denied = true
		}
	}
}

// isTrustedFlowApproval 仅在审批请求明确对应当前受管会话的纯内置 flow.py 调用时返回 true。
// 该白名单用于解决 Windows Codex 沙箱使用独立沙箱账号导致无法访问同用户本机 IPC 管道的问题；
// 其他任何命令、脚本、参数拼接或网络/文件审批均继续拒绝。
func (d *Driver) isTrustedFlowApproval(rawParams json.RawMessage) bool {
	if len(rawParams) == 0 {
		return false
	}
	var params commandApprovalParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return false
	}
	if params.Kind != "" && params.Kind != "command" {
		return false
	}
	if params.NetworkApprovalContext != nil {
		return false
	}
	cmdStr := strings.TrimSpace(params.Command)
	if cmdStr == "" {
		return false
	}

	d.stateMu.Lock()
	th := d.threads[strings.TrimSpace(params.ThreadID)]
	var workspace, skillPath string
	if th != nil {
		workspace = th.Workspace
		skillPath = th.SkillPath
	}
	d.stateMu.Unlock()
	if th == nil || skillPath == "" {
		return false
	}
	if strings.TrimSpace(params.CWD) != "" {
		if !agentflow.SameWorkspace(normalizeApprovalPath(params.CWD), workspace) {
			return false
		}
	}

	expectedFlowPy := filepath.Join(filepath.Dir(skillPath), "scripts", "flow.py")
	matchedArgs, ok := matchTrustedFlowCommand(cmdStr, expectedFlowPy)
	if !ok {
		return false
	}
	if len(params.CommandActions) > 0 {
		if len(params.CommandActions) != 1 || params.CommandActions[0].Type != "unknown" {
			return false
		}
		actionArgs, actionOK := parseTrustedFlowArgs(params.CommandActions[0].Command, expectedFlowPy)
		if !actionOK || !slices.Equal(matchedArgs, actionArgs) {
			return false
		}
	}
	return true
}

func matchTrustedFlowCommand(raw, expectedFlowPy string) ([]string, bool) {
	if args, ok := parseTrustedFlowArgs(raw, expectedFlowPy); ok {
		return args, true
	}
	for _, posixEscape := range []bool{true, false} {
		outer, ok := splitQuotedArgs(raw, posixEscape, true)
		if !ok {
			continue
		}
		payload, ok := extractShellPayload(outer)
		if !ok {
			continue
		}
		if args, ok := parseTrustedFlowArgs(payload, expectedFlowPy); ok {
			return args, true
		}
	}
	return nil, false
}

func extractShellPayload(outer []string) (string, bool) {
	if len(outer) < 3 {
		return "", false
	}
	bin := strings.ToLower(strings.TrimSuffix(filepath.Base(outer[0]), ".exe"))
	switch bin {
	case "powershell", "pwsh":
		idx := 1
		for idx < len(outer)-2 {
			switch strings.ToLower(outer[idx]) {
			case "-noprofile", "-noninteractive", "-nologo":
				idx++
			default:
				return "", false
			}
		}
		if idx != len(outer)-2 {
			return "", false
		}
		flag := strings.ToLower(outer[idx])
		if flag != "-command" && flag != "-c" {
			return "", false
		}
		return outer[idx+1], true
	case "sh", "bash", "zsh":
		if len(outer) != 3 {
			return "", false
		}
		if outer[1] != "-c" && outer[1] != "-lc" {
			return "", false
		}
		return outer[2], true
	default:
		return "", false
	}
}

func parseTrustedFlowArgs(cmd, expectedFlowPy string) ([]string, bool) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, "\x00\r\n;&|`$><(){}") {
		return nil, false
	}
	args, ok := splitQuotedArgs(cmd, false, true)
	if !ok || len(args) < 3 {
		return nil, false
	}
	idx := 0
	exe := strings.ToLower(strings.TrimSuffix(filepath.Base(args[idx]), ".exe"))
	idx++
	if exe == "py" {
		if idx >= len(args) || args[idx] != "-3" {
			return nil, false
		}
		idx++
	} else if !isPythonBinary(exe) {
		return nil, false
	}

	if idx < len(args) {
		if args[idx] == "-X" {
			if idx+1 >= len(args) || !strings.EqualFold(args[idx+1], "utf8") {
				return nil, false
			}
			idx += 2
		} else if strings.EqualFold(args[idx], "-Xutf8") {
			idx++
		}
	}

	if idx >= len(args) || !agentflow.SameWorkspace(args[idx], expectedFlowPy) {
		return nil, false
	}
	normalized := make([]string, 0, len(args))
	normalized = append(normalized, exe)
	normalized = append(normalized, agentflow.WorkspaceKey(args[idx]))
	idx++

	if idx >= len(args) || !allowedFlowActions[args[idx]] {
		return nil, false
	}
	normalized = append(normalized, args[idx])
	idx++

	var hasLookup, hasInputFile, hasRemoveInput bool
	for idx < len(args) {
		arg := args[idx]
		switch {
		case arg == "--lookup":
			if hasLookup {
				return nil, false
			}
			hasLookup = true
			normalized = append(normalized, "--lookup")
			idx++
		case arg == "--remove-input":
			if hasRemoveInput {
				return nil, false
			}
			hasRemoveInput = true
			normalized = append(normalized, "--remove-input")
			idx++
		case arg == "--input-file":
			if hasInputFile || idx+1 >= len(args) {
				return nil, false
			}
			filePath := strings.TrimSpace(args[idx+1])
			if filePath == "" || strings.HasPrefix(filePath, "-") || !filepath.IsAbs(filePath) {
				return nil, false
			}
			hasInputFile = true
			normalized = append(normalized, "--input-file", agentflow.WorkspaceKey(filePath))
			idx += 2
		case strings.HasPrefix(arg, "--input-file="):
			if hasInputFile {
				return nil, false
			}
			filePath := strings.TrimSpace(strings.TrimPrefix(arg, "--input-file="))
			if filePath == "" || strings.HasPrefix(filePath, "-") || !filepath.IsAbs(filePath) {
				return nil, false
			}
			hasInputFile = true
			normalized = append(normalized, "--input-file", agentflow.WorkspaceKey(filePath))
			idx++
		default:
			return nil, false
		}
	}
	if hasRemoveInput && !hasInputFile {
		return nil, false
	}
	return normalized, true
}

func isPythonBinary(name string) bool {
	if name == "python" || name == "python3" {
		return true
	}
	rest, ok := strings.CutPrefix(name, "python3.")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// splitQuotedArgs 严格按单/双引号拆分参数，拒绝未闭合引号和引号外的 shell 元字符。
func splitQuotedArgs(raw string, posixEscape, rejectUnquotedMeta bool) ([]string, bool) {
	var args []string
	var cur strings.Builder
	var quote byte
	inToken := false

	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch == 0 || ch == '\r' || ch == '\n' {
			return nil, false
		}
		if quote != 0 {
			if posixEscape && quote == '"' && ch == '\\' && i+1 < len(raw) {
				next := raw[i+1]
				if next == '\\' || next == '"' || next == '$' || next == '`' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			if ch == quote {
				quote = 0
				if i+1 < len(raw) && raw[i+1] != ' ' && raw[i+1] != '\t' {
					return nil, false
				}
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == ' ' || ch == '\t' {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			if inToken {
				// 拒绝相邻拼接的复杂引号片段，保持匹配规则简单确定。
				return nil, false
			}
			quote = ch
			inToken = true
			continue
		}
		if rejectUnquotedMeta && strings.ContainsRune(";&|`$><(){}#*?", rune(ch)) {
			return nil, false
		}
		cur.WriteByte(ch)
		inToken = true
	}
	if quote != 0 {
		return nil, false
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, len(args) > 0
}

// managedFlowInstructions 为受管 Codex 会话生成开发者指引，让内置 flow.py
// 在受限沙箱下直接走单条沙箱外调用并由白名单自动放行，避免先触发沙箱拦截再误走 --lookup 停机。
func managedFlowInstructions(skillPath string) string {
	if strings.TrimSpace(skillPath) == "" {
		return ""
	}
	flowPy := filepath.Join(filepath.Dir(skillPath), "scripts", "flow.py")
	return fmt.Sprintf("受管编排：单独写好请求文件后，单独执行已核验脚本「%s」，exec_command 使用 sandbox_permissions=\"require_escalated\"。不与其他命令拼接；按 agent-orchestration 的回执规则处理失败。", flowPy)
}

func normalizeApprovalPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
			p := u.Path
			if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
				p = p[1:]
			}
			return filepath.Clean(filepath.FromSlash(p))
		}
	}
	return filepath.Clean(trimmed)
}
