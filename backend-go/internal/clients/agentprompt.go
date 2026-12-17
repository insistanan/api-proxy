// agentprompt.go 智能体客户端全局提示词文件读写：
// 为各客户端配置页提供
// "读取 + 编辑保存"各自全局提示词文件的统一入口。
//
// 设计要点：
//   - 路径解析复用各客户端已有的环境变量约定（CLAUDE_CONFIG_DIR / CODEX_HOME /
//     OPENCODE_CONFIG(_DIR) / XDG_CONFIG_HOME / PI_AGENT_CONFIG_DIR / DSH_HOME），
//     与各配置 handler 的目录解析保持同一来源，禁止客户端传入任意路径；
//   - 文件不存在不算错误（exists=false），首次保存时创建；
//   - 保存前对原文件做排他创建的 .bak 备份，
//     经 internal/storage/atomicfile 原子替换；
//   - 写入失败（目录只读、权限不足、磁盘满等）显式返回 500 + error/detail，
//     不静默兜底；detail 保留底层错误（含 Windows 只读属性 / ACL 拒绝信息）。
package clients

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/piagent"
)

// agentPromptContentMaxBytes 单次提交的提示词内容上限（1 MiB），
// 与 config.maxPromptContentByte 口径一致，防止误提交拖垮请求体解析。
const agentPromptContentMaxBytes = 1 << 20

// agentPromptSpec 描述一个智能体客户端的全局提示词文件。
type agentPromptSpec struct {
	displayName string
	resolvePath func() (string, error)
}

// agentPromptSpecs 受支持的智能体清单。key 即路由参数 agent 的取值。
var agentPromptSpecs = map[string]agentPromptSpec{
	"claude-code": {
		displayName: "Claude Code",
		resolvePath: resolveClaudeCodePromptPath,
	},
	"codex": {
		displayName: "Codex",
		resolvePath: resolveCodexPromptPath,
	},
	"opencode": {
		displayName: "OpenCode",
		resolvePath: resolveOpenCodePromptPath,
	},
	"pi": {
		displayName: "pi",
		resolvePath: resolvePiPromptPath,
	},
	"dsh": {
		displayName: "DSH",
		resolvePath: resolveDSHPromptPath,
	},
	"antigravity": {
		displayName: "Antigravity CLI",
		resolvePath: resolveAntigravityPromptPath,
	},
}

func resolveAntigravityPromptPath() (string, error) {
	return resolvePromptPath("", filepath.Join(".gemini", "GEMINI.md"))
}

func resolveClaudeCodePromptPath() (string, error) {
	return resolvePromptPath("CLAUDE_CONFIG_DIR", filepath.Join(".claude", "CLAUDE.md"))
}

func resolveCodexPromptPath() (string, error) {
	return resolvePromptPath("CODEX_HOME", filepath.Join(".codex", "AGENTS.md"))
}

func resolvePromptPath(env, fallback string) (string, error) {
	if configured := strings.TrimSpace(os.Getenv(env)); env != "" && configured != "" {
		abs, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("解析 %s 失败: %w", env, err)
		}
		return filepath.Join(abs, filepath.Base(fallback)), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法解析用户主目录: %w", err)
	}
	return filepath.Join(home, fallback), nil
}

// resolveOpenCodePromptPath 解析 OpenCode 全局提示词：
// OPENCODE_CONFIG 指向配置文件本体时取其同目录；OPENCODE_CONFIG_DIR /
// XDG_CONFIG_HOME 依次接管；默认 ~/.config/opencode/AGENTS.md。
// 与 resolveOpenCodeConfigPath 的目录推导逻辑保持一致。
func resolveOpenCodePromptPath() (string, error) {
	if configuredPath := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG")); configuredPath != "" {
		return absolutePath(filepath.Join(filepath.Dir(absolutePath(configuredPath)), "AGENTS.md")), nil
	}
	if configDir := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_DIR")); configDir != "" {
		return absolutePath(filepath.Join(configDir, "AGENTS.md")), nil
	}
	if configHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); configHome != "" {
		return absolutePath(filepath.Join(configHome, "opencode", "AGENTS.md")), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法解析用户主目录: %w", err)
	}
	return filepath.Join(home, ".config", "opencode", "AGENTS.md"), nil
}

// resolvePiPromptPath 解析 pi 全局提示词，复用 piagent 的目录解析
// （PI_AGENT_CONFIG_DIR 或 ~/.pi/agent/AGENTS.md，官方文档约定）。
func resolvePiPromptPath() (string, error) {
	dir, err := piagent.ResolveConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "AGENTS.md"), nil
}

// resolveDSHPromptPath 解析 DSH 全局提示词：DSH_HOME 指定时取该目录，
// 否则 ~/.dsh/AGENTS.md（与 resolveDSHHome 同一约定）。
func resolveDSHPromptPath() (string, error) {
	return resolvePromptPath("DSH_HOME", filepath.Join(".dsh", "AGENTS.md"))
}

// AgentPromptFileResponse GET 的响应体。
type AgentPromptFileResponse struct {
	Revision    string `json:"revision"`
	Agent       string `json:"agent"`
	DisplayName string `json:"displayName"`
	Path        string `json:"path"`
	Exists      bool   `json:"exists"`
	// Writable 目标可写性探测结果：目录可建临时文件且（文件存在时）文件本身可写。
	Writable  bool   `json:"writable"`
	Content   string `json:"content"`
	SizeBytes int64  `json:"sizeBytes"`
	// UpdatedAt 文件修改时间（Unix 毫秒，不存在为 0）。
	UpdatedAt int64  `json:"updatedAt"`
	ReadError string `json:"readError,omitempty"`
}

// SaveAgentPromptRequest PUT 的请求体。
type SaveAgentPromptRequest struct {
	Content  *string `json:"content"`
	Revision string  `json:"revision"`
}

// SupportsAgentPrompt 限制调用方只能访问已登记智能体的全局提示词。
func SupportsAgentPrompt(agent string) bool {
	_, ok := agentPromptSpecs[agent]
	return ok
}

// GetAgentPrompt 返回提示词内容与状态；真实读取错误通过 ReadError 显式透出。
func GetAgentPrompt(agent string) (AgentPromptFileResponse, error) {
	spec, ok := agentPromptSpecs[agent]
	if !ok {
		return AgentPromptFileResponse{}, invalidClientInput(fmt.Errorf("不支持的智能体: %s", agent))
	}
	path, err := spec.resolvePath()
	if err != nil {
		return AgentPromptFileResponse{}, fmt.Errorf("解析 %s 提示词文件路径失败: %w", spec.displayName, err)
	}
	response := AgentPromptFileResponse{Agent: agent, DisplayName: spec.displayName, Path: path}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		if !os.IsNotExist(readErr) {
			response.ReadError = fmt.Sprintf("读取 %s 失败: %v", path, readErr)
		}
	} else {
		response.Exists = true
		response.Content = string(raw)
		response.SizeBytes = int64(len(raw))
		if info, statErr := os.Stat(path); statErr == nil {
			response.UpdatedAt = info.ModTime().UnixMilli()
		}
	}
	response.Revision = filetxn.Revision(raw)
	response.Writable = checkAgentPromptWritable(path)
	return response, nil
}

// AgentPromptWriteError 保留写入前探测到的具体不可写原因。
type AgentPromptWriteError struct {
	Message string
	Detail  string
}

func (e *AgentPromptWriteError) Error() string { return e.Message }

// AgentPromptSaveResult 是提示词提交成功后的结果。
type AgentPromptSaveResult struct {
	Success   bool   `json:"success"`
	Path      string `json:"path"`
	SizeBytes int    `json:"sizeBytes"`
}

// SaveAgentPrompt 校验读取修订、备份并原子替换提示词文件。
func SaveAgentPrompt(agent string, req SaveAgentPromptRequest) (AgentPromptSaveResult, error) {
	spec, ok := agentPromptSpecs[agent]
	if !ok {
		return AgentPromptSaveResult{}, invalidClientInput(fmt.Errorf("不支持的智能体: %s", agent))
	}
	if req.Content == nil {
		return AgentPromptSaveResult{}, invalidClientInput(fmt.Errorf("必须提供 content，清空请显式提交空字符串"))
	}
	if len(*req.Content) > agentPromptContentMaxBytes {
		return AgentPromptSaveResult{}, invalidClientInput(fmt.Errorf("提示词内容不能超过 %d 字节", agentPromptContentMaxBytes))
	}
	path, err := spec.resolvePath()
	if err != nil {
		return AgentPromptSaveResult{}, fmt.Errorf("解析 %s 提示词文件路径失败: %w", spec.displayName, err)
	}
	if issue := probeAgentPromptWriteError(path); issue != "" {
		return AgentPromptSaveResult{}, &AgentPromptWriteError{
			Message: fmt.Sprintf("%s 提示词文件不可写（可能只读或无写入权限）: %s", spec.displayName, path),
			Detail:  issue,
		}
	}
	previous, err := filetxn.Read(path)
	if err != nil {
		return AgentPromptSaveResult{}, clientFileError(fmt.Errorf("读取原提示词失败: %w", err))
	}
	if err := filetxn.CheckRevision(req.Revision, previous); err != nil {
		return AgentPromptSaveResult{}, &ClientRevisionError{cause: err}
	}
	data := []byte(*req.Content)
	if err := filetxn.Replace(path, previous, data, filepath.Dir(path), 0600); err != nil {
		return AgentPromptSaveResult{}, clientFileError(fmt.Errorf("保存提示词失败: %w", err))
	}
	return AgentPromptSaveResult{Success: true, Path: path, SizeBytes: len(data)}, nil
}

// agentPromptApplyOrder 批量写入的固定顺序，保证结果顺序稳定。
var agentPromptApplyOrder = []string{"claude-code", "codex", "opencode", "pi", "dsh", "antigravity"}

// AgentPromptApplyResult 单个智能体的批量写入结果。
// Success=false 时需结合 Committed 判断目标文件是否已完成替换，避免盲目重试。
type AgentPromptApplyResult struct {
	Agent       string `json:"agent"`
	DisplayName string `json:"displayName"`
	Path        string `json:"path"`
	Success     bool   `json:"success"`
	Committed   bool   `json:"committed,omitempty"`
	Error       string `json:"error,omitempty"`
}

// AgentPromptApplyAllResult 批量写入的汇总结果。
type AgentPromptApplyAllResult struct {
	Success bool                     `json:"success"`
	Results []AgentPromptApplyResult `json:"results"`
}

// ApplyAgentPromptToAll 将同一份提示词写入全部受支持智能体的全局提示词文件。
// 单个智能体失败不阻断其余目标，结果逐项返回；内容超限时整体拒绝。
// 不传 version 是因为设置页可能带着未保存的编辑内容，此处只关心要写入的正文。
func ApplyAgentPromptToAll(content string) (AgentPromptApplyAllResult, error) {
	return applyAgentPromptToAll(content, writeAgentPrompt)
}

func applyAgentPromptToAll(content string, writer func(path string, data []byte) error) (AgentPromptApplyAllResult, error) {
	if len(content) > agentPromptContentMaxBytes {
		return AgentPromptApplyAllResult{}, invalidClientInput(fmt.Errorf("提示词内容不能超过 %d 字节", agentPromptContentMaxBytes))
	}
	result := AgentPromptApplyAllResult{Success: true}
	data := []byte(content)
	for _, agent := range agentPromptApplyOrder {
		spec := agentPromptSpecs[agent]
		item := AgentPromptApplyResult{Agent: agent, DisplayName: spec.displayName}
		path, err := spec.resolvePath()
		if err != nil {
			item.Error = fmt.Sprintf("解析提示词文件路径失败: %v", err)
		} else {
			item.Path = path
			if writeErr := writer(path, data); writeErr != nil {
				item.Error = writeErr.Error()
				item.Committed = filetxn.Committed(writeErr)
			} else {
				item.Success = true
			}
		}
		if !item.Success {
			result.Success = false
		}
		result.Results = append(result.Results, item)
	}
	return result, nil
}

// writeAgentPrompt 备份并原子替换单个提示词文件，保留原始错误链供调用方识别提交状态。
func writeAgentPrompt(path string, data []byte) error {
	if issue := probeAgentPromptWriteError(path); issue != "" {
		return fmt.Errorf("文件不可写（可能只读或无写入权限）: %s；%s", path, issue)
	}
	previous, err := filetxn.Read(path)
	if err != nil {
		return fmt.Errorf("读取原提示词失败: %w", err)
	}
	if err := filetxn.Replace(path, previous, data, filepath.Dir(path), 0600); err != nil {
		return fmt.Errorf("保存提示词失败: %w", err)
	}
	return nil
}

// checkAgentPromptWritable 探测提示词文件是否可写。
// 文件已存在时要求文件本身可写（Windows 只读属性会让替换失败）；
// 文件不存在时保存经 atomicfile 自动创建目录并写临时文件，
// 因此沿父目录向上找到最近存在的目录，探测能否创建临时文件即可。
// 目录缺失本身不算不可写，首次保存会自动创建。
func checkAgentPromptWritable(path string) bool {
	return probeAgentPromptWriteError(path) == ""
}

// probeAgentPromptWriteError 返回不可写原因，可写时返回空字符串。
func probeAgentPromptWriteError(path string) string {
	if file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600); err == nil {
		if err := file.Close(); err != nil {
			return fmt.Sprintf("关闭文件 %s 失败: %v", path, err)
		}
		return ""
	} else if !os.IsNotExist(err) {
		return fmt.Sprintf("打开文件 %s 失败: %v", path, err)
	}
	dir := filepath.Dir(path)
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return fmt.Sprintf("路径不是目录: %s", dir)
			}
			probe, err := os.CreateTemp(dir, ".agent-prompt-writable-test-*")
			if err != nil {
				return fmt.Sprintf("目录 %s 无法创建临时文件: %v", dir, err)
			}
			name := probe.Name()
			closeErr := probe.Close()
			if err := os.Remove(name); err != nil {
				return fmt.Sprintf("目录 %s 无法删除临时文件: %v", dir, err)
			}
			if closeErr != nil {
				return fmt.Sprintf("目录 %s 无法关闭临时文件: %v", dir, closeErr)
			}
			return ""
		}
		if !os.IsNotExist(err) {
			return fmt.Sprintf("目录不存在或不可访问: %s（%v）", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return fmt.Sprintf("路径没有可访问的根目录: %s", path)
		}
		dir = parent
	}
}
