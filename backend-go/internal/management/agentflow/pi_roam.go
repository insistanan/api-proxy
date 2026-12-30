package agentflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// PiRoamDriver 只调用默认实例的本机插件。使用同一安装附带的客户端验证服务端，不读取服务凭据。
type PiRoamDriver struct{ node, module, data string }

var roamBuild = regexp.MustCompile(`(?i)pi-roam[\\/]([0-9]{8,20})`)

func NewPiRoamDriver(ctx context.Context) (*PiRoamDriver, error) {
	binary, err := exec.LookPath("pi-roam")
	if err != nil {
		return nil, errors.New("未找到 pi-roam")
	}
	script, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, err
	}
	base := filepath.Dir(script)
	var node, module string
	if strings.EqualFold(filepath.Ext(script), ".cmd") {
		raw, err := os.ReadFile(script)
		if err != nil {
			return nil, err
		}
		match := roamBuild.FindSubmatch(raw)
		if len(match) != 2 {
			return nil, errors.New("无法识别 Pi Roam Windows 安装目录")
		}
		build := filepath.Join(base, "..", "pi-roam", string(match[1]))
		node = filepath.Join(build, "node", "bin", "node.exe")
		module = filepath.Join(build, "node_modules", "@earendil-works", "pi-roam", "dist", "src", "local-socket.js")
	} else {
		node, err = exec.LookPath("node")
		if err != nil {
			return nil, err
		}
		module = filepath.Join(base, "src", "local-socket.js")
	}
	if _, err := os.Stat(module); err != nil {
		return nil, errors.New("此 Pi Roam 安装未提供本机通信模块")
	}
	cmd, err := RPCCommand(binary, []string{"paths", "--json"}, "Pi Roam")
	if err != nil {
		return nil, err
	}
	var paths struct {
		Data string `json:"data"`
	}
	var output bytes.Buffer
	cmd.Stdout = &output
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { TerminateProcess(cmd, "Pi Roam") })
	defer stop()
	if cmd.Wait() != nil || json.Unmarshal(output.Bytes(), &paths) != nil || !filepath.IsAbs(paths.Data) {
		return nil, errors.New("无法定位 Pi Roam 默认实例")
	}
	return &PiRoamDriver{node: node, module: module, data: paths.Data}, nil
}
func (d *PiRoamDriver) ID() string { return "pi-roam" }
func (d *PiRoamDriver) Scope() string {
	return fmt.Sprintf("pi-roam:%x", sha256.Sum256([]byte(WorkspaceKey(d.data))))
}

const roamBridge = `import {pathToFileURL} from 'node:url';
import {readFileSync} from 'node:fs';
const {askServer}=await import(pathToFileURL(process.argv[1]).href);
const args=JSON.parse(readFileSync(0,'utf8'));
const reply=await askServer(process.argv[2],{kind:'command',name:'apx-flow',args},15000);
if(reply.kind!=='answered'||reply.answer.kind!=='answer')process.exit(1);
process.stdout.write(JSON.stringify(reply.answer.value));`

type roamRequest struct {
	Op        string `json:"op"`
	Workspace string `json:"workspace,omitempty"`
	Session   string `json:"session,omitempty"`
	Message   string `json:"message,omitempty"`
	Previous  string `json:"previous,omitempty"`
	Text      string `json:"text,omitempty"`
	Model     string `json:"model,omitempty"`
	Level     string `json:"level,omitempty"`
}
type roamReply struct {
	Version   int    `json:"version"`
	Session   string `json:"session"`
	Message   string `json:"message"`
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	Level     string `json:"level"`
	State     string `json:"state"`
	Text      string `json:"text"`
}

func (d *PiRoamDriver) call(ctx context.Context, req roamRequest) (roamReply, error) {
	var reply roamReply
	raw, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.node, "--input-type=module", "-e", roamBridge, d.module, d.data)
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil || len(out) > 512<<10 || DecodeRequest(out, &reply) != nil || reply.Version != 1 {
		return roamReply{}, errors.New("请确认 Pi Roam 默认实例正在运行且已加载 apx.flow 插件")
	}
	if req.Op != "probe" && (!validIdentity(reply.Session) || req.Session != "" && reply.Session != req.Session || !SameWorkspace(req.Workspace, reply.Workspace) || req.Message != reply.Message) {
		return roamReply{}, errors.New("Pi Roam 返回的会话、工作区或轮次不符")
	}
	return reply, nil
}
func (d *PiRoamDriver) Ready(ctx context.Context) error {
	_, err := d.call(ctx, roamRequest{Op: "probe"})
	return err
}
func (d *PiRoamDriver) Create(ctx context.Context, req CreateSessionRequest) (SessionIdentity, error) {
	if req.Client != d.ID() || req.Model != "" || req.ThinkingLevel != "" && req.ThinkingLevel != DefaultThinkingLevel || validateWorkspacePath(req.Workspace) != nil {
		return SessionIdentity{}, RejectedError("create", "Pi Roam 仅支持实例默认模型和等级，请核对工作区")
	}
	r, err := d.call(ctx, roamRequest{Op: "create", Workspace: req.Workspace})
	if err != nil {
		return SessionIdentity{}, UnknownError("create", err.Error())
	}
	return SessionIdentity{SessionID: r.Session, Model: r.Model, ThinkingLevel: r.Level}, nil
}
func (d *PiRoamDriver) Send(ctx context.Context, req SendRequest) (SendReceipt, error) {
	if req.PreviousMessageID != "" && req.PreviousIdle != "roam-idle-"+req.PreviousMessageID || req.PreviousMessageID == "" && req.PreviousIdle != "" {
		return SendReceipt{}, RejectedError("send", "Pi Roam 会话边界不符")
	}
	if req.Client != d.ID() || len(req.Images) > 0 || req.MessageID == "" {
		return SendReceipt{}, RejectedError("send", "Pi Roam 只接收文字任务")
	}
	r, err := d.call(ctx, roamRequest{Op: "send", Session: req.SessionID, Workspace: req.Workspace, Message: req.MessageID, Previous: req.PreviousMessageID, Model: req.Model, Level: req.ThinkingLevel, Text: nativePrompt(req)})
	if err != nil || r.State != "queued" {
		return SendReceipt{}, UnknownError("send", "Pi Roam 未确认任务入队，请核对原会话")
	}
	return SendReceipt{MessageID: r.Message, Queued: true, Model: r.Model, ThinkingLevel: r.Level}, nil
}
func (d *PiRoamDriver) Observe(ctx context.Context, req ObserveRequest) (ObserveResult, error) {
	op := "observe"
	if req.ConfigOnly {
		op = "config"
	}
	r, err := d.call(ctx, roamRequest{Op: op, Session: req.SessionID, Workspace: req.Workspace, Message: req.MessageID})
	if err != nil {
		return ObserveResult{}, err
	}
	if req.ConfigOnly {
		return ObserveResult{State: ObserveConfig, Model: r.Model, ThinkingLevel: r.Level}, nil
	}
	switch r.State {
	case "working":
		return ObserveResult{State: ObserveQueued}, nil
	case "answered":
		return nativeResult(req.MessageID, "roam-idle-"+req.MessageID, r.Text), nil
	default:
		return ObserveResult{State: ObserveUnknown, Reason: "Pi Roam 尚未确认该轮交付"}, nil
	}
}
func (d *PiRoamDriver) Interrupt(_ context.Context, _ InterruptRequest) (InterruptResult, error) {
	return InterruptResult{}, RejectedError("interrupt", "Pi Roam 仅支持会话级中断，请在原会话核对并停止")
}

func nativePrompt(req SendRequest) string {
	return req.Prompt + "\n\n本轮由原生客户端直接交付，不调用编排工具。仅在完成时，最终回复第一行单独写 APX-FINISH " + req.MessageID + "，从第二行起写成果、依据和未验证项；未完成不要写该标记。"
}
func nativeResult(message, idle, text string) ObserveResult {
	r := ObserveResult{State: ObserveEnded, Delivered: true, EndOutcome: OutcomeFailed, EndIdle: idle, Reason: "未收到本轮有效的原生交付"}
	first, body, ok := strings.Cut(strings.TrimSpace(text), "\n")
	if ok && strings.TrimSpace(first) == "APX-FINISH "+message && validateTaskInput(body) == nil {
		r.Delivery, r.EndOutcome, r.Reason = body, OutcomeSucceeded, ""
	}
	return r
}
