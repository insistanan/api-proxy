package codexrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 原生输入没有网关的 clientUserMessageId，按服务端轮次 ID 重新定位，不能用最后一条消息代替。
const originPrefix = "codex-native-"

type nativeThread struct {
	Path   string `json:"path"`
	Status struct {
		Type string `json:"type"`
	} `json:"status"`
	ID       string       `json:"id"`
	CWD      string       `json:"cwd"`
	Model    string       `json:"model"`
	Provider string       `json:"modelProvider"`
	Level    string       `json:"reasoningEffort"`
	Turns    []nativeTurn `json:"turns"`
}

type nativeTurn struct {
	CompletedAt *int64 `json:"completedAt"`
	ID          string `json:"id"`
	Status      string `json:"status"`
	Items       []struct {
		Type     string `json:"type"`
		ClientID string `json:"clientId"`
		Content  []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"items"`
}

func readNativeThread(ctx context.Context, srv *appServer, session, workspace string) (*nativeThread, error) {
	var result struct {
		Thread nativeThread `json:"thread"`
	}
	if _, err := srv.call(ctx, "thread/read", map[string]any{"threadId": session, "includeTurns": true}, &result); err != nil {
		return nil, errors.New("无法读取 Codex 原生轮次")
	}
	th := &result.Thread
	if th.ID != session || !agentflow.SameWorkspace(th.CWD, workspace) || len(th.Turns) == 0 {
		return nil, errors.New("无法确认 Codex 原生会话和工作区")
	}
	return th, nil
}

// 外部 CLI 的未加载线程没有可靠的运行态。只认当前轮次尚未返回的内置脚本调用，
// 不把缺失结束事件、终端传入的线程 ID 或历史中的技能名当作授权。
func (th *nativeThread) pendingSkillCall(home string, paths []string) bool {
	dir := filepath.Join(home, "sessions")
	relative, err := filepath.Rel(dir, th.Path)
	if err != nil || !filepath.IsLocal(relative) || !strings.HasSuffix(filepath.Base(relative), "-"+th.ID+".jsonl") {
		return false
	}
	file, err := os.OpenInRoot(dir, relative)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// 旧记录不参与本轮授权；当前轮次超过上限则拒绝，不猜测归属。
	offset := max(0, info.Size()-(16<<20))
	if _, err := file.Seek(offset, 0); err != nil {
		return false
	}
	scan := bufio.NewScanner(file)
	scan.Buffer(nil, 16<<20)
	if offset > 0 {
		scan.Scan()
	}
	var active, command string
	var called time.Time
	for scan.Scan() {
		var row struct {
			Timestamp time.Time `json:"timestamp"`
			Type      string    `json:"type"`
			Payload   struct {
				Type string `json:"type"`
				Turn string `json:"turn_id"`
				Name string `json:"name"`
				Call string `json:"call_id"`
				Args string `json:"arguments"`
			} `json:"payload"`
		}
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			return false
		}
		p := row.Payload
		switch row.Type {
		case "event_msg":
			switch p.Type {
			case "task_started":
				active, command = p.Turn, ""
			case "task_complete", "turn_aborted", "turn_cancelled", "error":
				active, command = "", ""
			}
		case "response_item":
			if active == "" {
				continue
			}
			command = ""
			if p.Type != "function_call" || p.Call == "" || (p.Name != "exec_command" && p.Name != "shell_command") {
				continue
			}
			var args struct {
				Cmd     string `json:"cmd"`
				Command string `json:"command"`
			}
			if json.Unmarshal([]byte(p.Args), &args) != nil {
				return false
			}
			command, called = agentflow.FirstNonEmpty(args.Cmd, args.Command), row.Timestamp
		}
	}
	age := time.Since(called)
	if scan.Err() != nil || active != th.Turns[len(th.Turns)-1].ID || command == "" || age < 0 || age > 2*time.Minute {
		return false
	}
	for _, path := range paths {
		expected := filepath.Join(filepath.Dir(path), "scripts", "flow.py")
		if _, ok := matchTrustedFlowCommand(command, expected); ok {
			return true
		}
	}
	return false
}

func (th *nativeThread) source(scope string) (agentflow.LocalSource, error) {
	var empty agentflow.LocalSource
	last := len(th.Turns) - 1
	t := th.Turns[last]
	if t.ID == "" || t.Status != "inProgress" || len(t.Items) == 0 || t.Items[0].Type != "userMessage" || strings.HasPrefix(t.Items[0].ClientID, "msg_apxf_") {
		return empty, errors.New("未找到正在执行的 Codex 原生用户输入")
	}
	for _, prior := range th.Turns[:last] {
		if prior.Status == "inProgress" || prior.ID == t.ID {
			return empty, errors.New("Codex 活动轮次不唯一")
		}
	}
	for _, item := range t.Items[1:] {
		if item.Type == "userMessage" {
			return empty, errors.New("Codex 轮次包含多条用户输入")
		}
	}
	var parts []string
	for _, p := range t.Items[0].Content {
		if p.Type != "text" {
			return empty, errors.New("Codex 原生接力目前只支持文字输入")
		}
		parts = append(parts, p.Text)
	}
	prompt := strings.TrimSpace(strings.Join(parts, "\n"))
	// Codex 的显式技能语法为 $skill。只在首个完整词匹配时承认选择，不能借用其他会话的自动接力设置。
	head, _, _ := strings.Cut(strings.ReplaceAll(strings.ReplaceAll(prompt, "\n", " "), "\t", " "), " ")
	if head != "$agent-orchestration" {
		return empty, errors.New("请在本条 Codex 输入开头显式选择 $agent-orchestration")
	}
	source := agentflow.LocalSource{Client: "codex", Scope: scope, SessionID: th.ID, Workspace: th.CWD, MessageID: originPrefix + t.ID, Prompt: prompt, SelectedSkill: true, Model: reportedModel(th.Provider, th.Model), ThinkingLevel: agentflow.FirstNonEmpty(th.Level, agentflow.DefaultThinkingLevel)}
	if last > 0 {
		prev := th.Turns[last-1]
		if prev.ID == "" || !endedStatus(prev.Status) {
			return empty, errors.New("未确认上一轮 Codex 输入已结束")
		}
		source.PreviousIdle = codexEndIdle(prev.ID, "")
	}
	return source, nil
}

func endedStatus(state string) bool {
	return state == "completed" || state == "failed" || state == "interrupted"
}

func (th *nativeThread) observeOrigin(messageID string) agentflow.ObserveResult {
	unknown := agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "无法确认 Codex 原生轮次结束边界"}
	var matched *nativeTurn
	for i := range th.Turns {
		t := &th.Turns[i]
		if originPrefix+t.ID != messageID {
			continue
		}
		if matched != nil || t.ID == "" {
			return unknown
		}
		matched = t
	}
	if matched == nil {
		return unknown
	}
	if matched.Status == "inProgress" {
		return agentflow.ObserveResult{State: agentflow.ObserveRunning, Delivered: true}
	}
	// 独立进程会把尚未结束的外部轮次投影为 interrupted，不能据此放行下游。
	if matched.Status == "interrupted" && matched.CompletedAt == nil {
		return unknown
	}
	if !endedStatus(matched.Status) {
		return unknown
	}
	return agentflow.ObserveResult{State: agentflow.ObserveEnded, Delivered: true, EndIdle: codexEndIdle(matched.ID, ""), EndOutcome: mapTurnStatus(matched.Status)}
}

func verifyOriginReturn(ctx context.Context, srv *appServer, req agentflow.SendRequest) error {
	thread, err := readNativeThread(ctx, srv, req.SessionID, req.Workspace)
	if err != nil {
		return err
	}
	last := thread.Turns[len(thread.Turns)-1]
	if thread.observeOrigin(req.PreviousMessageID).EndOutcome != agentflow.OutcomeSucceeded || last.Status != "completed" || originPrefix+last.ID != req.PreviousMessageID || codexEndIdle(last.ID, "") != req.PreviousIdle {
		return errors.New("Codex 原会话已变化，未发送验收请求")
	}
	return nil
}
