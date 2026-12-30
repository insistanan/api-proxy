package localipc

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

// Source 只在在线登记时读取原生输入。反馈依赖登记回执和内核中的不可变轮次身份。
type Source func(context.Context, Binding) (agentflow.LocalSource, error)

type Gateway struct {
	store  *agentflow.Store
	source Source
	root   string
}

type registration struct {
	Binding   Binding `json:"binding"`
	RunID     string  `json:"runId"`
	Turn      string  `json:"turn"`
	Scope     string  `json:"scope"`
	MessageID string  `json:"messageId"`
}

type envelope struct {
	Version int             `json:"version"`
	Action  string          `json:"action"`
	Lookup  bool            `json:"lookup,omitempty"`
	Body    json.RawMessage `json:"body"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func NewGateway(store *agentflow.Store, source Source) (*Gateway, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return openGateway(filepath.Join(home, ".api-proxy", "agent-flow"), store, source)
}

func openGateway(root string, store *agentflow.Store, source Source) (*Gateway, error) {
	if store == nil || source == nil {
		return nil, errors.New("编排存储或原生输入读取方不可用")
	}
	for _, name := range []string{"receipts", "pending", "rejected"} {
		if err := privateDir(filepath.Join(root, name)); err != nil {
			return nil, err
		}
	}
	return &Gateway{store: store, source: source, root: root}, nil
}

func readPrivate(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFrame {
		return nil, agentflow.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, agentflow.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFrame+1))
	if len(data) > maxFrame {
		return nil, agentflow.ErrInvalid
	}
	return data, err
}

func (g *Gateway) remember(binding Binding, source agentflow.LocalSource, receipt agentflow.LocalReceipt) (err error) {
	if !identifier.MatchString(receipt.Turn) {
		return agentflow.ErrInvalid
	}
	reg := registration{Binding: binding, RunID: receipt.RunID, Turn: receipt.Turn, Scope: source.Scope, MessageID: source.MessageID}
	dir := filepath.Join(g.root, "receipts")
	target := filepath.Join(dir, receipt.Turn+".json")
	f, err := os.CreateTemp(dir, ".writing-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	if err := json.NewEncoder(f).Encode(reg); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Link(f.Name(), target); !errors.Is(err, os.ErrExist) {
		return err
	}
	old, err := g.registered(binding, receipt.RunID, receipt.Turn)
	if err != nil {
		return err
	}
	if old.MessageID != source.MessageID || old.Scope != source.Scope {
		return agentflow.ErrConflict
	}
	return nil
}

func sameBinding(a, b Binding) bool {
	return a.Client == b.Client && a.SessionID == b.SessionID && agentflow.SameWorkspace(a.Workspace, b.Workspace)
}

func (g *Gateway) registered(binding Binding, runID, turn string) (agentflow.LocalSource, error) {
	var source agentflow.LocalSource
	if !identifier.MatchString(turn) || runID == "" {
		return source, agentflow.ErrInvalid
	}
	raw, err := readPrivate(filepath.Join(g.root, "receipts", turn+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return source, agentflow.ErrNotFound
	}
	if err != nil {
		return source, err
	}
	var reg registration
	if err := agentflow.DecodeRequest(raw, &reg); err != nil || !sameBinding(reg.Binding, binding) || reg.RunID != runID || reg.Turn != turn {
		return source, agentflow.ErrConflict
	}
	return agentflow.LocalSource{Client: binding.Client, SessionID: binding.SessionID, Workspace: binding.Workspace,
		Scope: reg.Scope, MessageID: reg.MessageID}, nil
}

func (g *Gateway) readSource(ctx context.Context, binding Binding) (agentflow.LocalSource, error) {
	started := time.Now()
	source, err := g.source(ctx, binding)
	slog.Debug("[AgentFlow-Source] 原生来源核验耗时", "client", binding.Client,
		"elapsed_ms", time.Since(started).Milliseconds(), "success", err == nil)
	return source, err
}

// verifySource 核对原生读取结果仍属于本次绑定的会话和工作区，防止跨会话借用登记或反馈。
func verifySource(source agentflow.LocalSource, binding Binding) error {
	if source.Client != binding.Client || source.SessionID != binding.SessionID || !agentflow.SameWorkspace(source.Workspace, binding.Workspace) {
		return agentflow.ErrConflict
	}
	return nil
}

func (g *Gateway) Handle(ctx context.Context, binding Binding, raw []byte) (agentflow.LocalReceipt, error) {
	return g.handle(ctx, binding, raw, "")
}

func (g *Gateway) handle(ctx context.Context, binding Binding, raw []byte, pendingName string) (agentflow.LocalReceipt, error) {
	var empty agentflow.LocalReceipt
	var req envelope
	if len(raw) > agentflow.MaxLocalRequest || agentflow.DecodeRequest(raw, &req) != nil || req.Version != agentflow.LocalProtocol {
		return empty, agentflow.ErrInvalid
	}
	started := time.Now()
	defer func() {
		slog.Debug("[AgentFlow-IPC] 本机请求耗时", "client", binding.Client, "action", req.Action,
			"lookup", req.Lookup, "elapsed_ms", time.Since(started).Milliseconds())
	}()
	if req.Action == "context" || req.Action == "append" || req.Action == "history" {
		if pendingName != "" {
			return empty, agentflow.ErrInvalid
		}
		if req.Action == "append" && req.Lookup {
			return g.store.LookupAppend(ctx, binding.Client, binding.SessionID, binding.Workspace, raw)
		}
		source, err := g.readSource(ctx, binding)
		if err != nil {
			return empty, err
		}
		if err := verifySource(source, binding); err != nil {
			return empty, err
		}
		return g.store.HandleLocal(ctx, source, raw)
	}
	if req.Action == "connect" {
		if pendingName != "" {
			return empty, agentflow.ErrInvalid
		}
		var source agentflow.LocalSource
		var receipt agentflow.LocalReceipt
		var err error
		if req.Lookup {
			receipt, source, err = g.store.LookupRegistration(ctx, binding.Client, binding.SessionID, binding.Workspace, raw)
		} else {
			source, err = g.readSource(ctx, binding)
			if err != nil {
				return empty, err
			}
			if err := verifySource(source, binding); err != nil {
				return empty, err
			}
			receipt, err = g.store.HandleLocal(ctx, source, raw)
		}
		if err != nil {
			return empty, err
		}
		if err := g.remember(binding, source, receipt); err != nil {
			log.Printf("[AgentFlow] 登记已提交，保存本机回执失败，%v", err)
			return empty, fmt.Errorf("%w: 登记已提交，本机回执未保存，请使用原编号 %s 查询回执", agentflow.ErrConflict, receipt.RequestID)
		}
		return receipt, nil
	}
	var body struct {
		RunID   string `json:"runId"`
		Turn    string `json:"turn"`
		EventID string `json:"eventId"`
	}
	if json.Unmarshal(req.Body, &body) != nil || !identifier.MatchString(body.EventID) ||
		pendingName != "" && (req.Lookup || body.EventID+".json" != pendingName) {
		return empty, agentflow.ErrInvalid
	}
	source, err := g.registered(binding, body.RunID, body.Turn)
	if err != nil {
		return empty, err
	}
	return g.store.HandleLocal(ctx, source, raw)
}

func (g *Gateway) consume(ctx context.Context, path string) error {
	data, err := readPrivate(path)
	if err != nil {
		return err
	}
	var in request
	if err := agentflow.DecodeRequest(data, &in); err != nil {
		return agentflow.ErrInvalid
	}
	_, err = g.handle(ctx, in.Binding, in.Request, filepath.Base(path))
	return err
}

// Drain 在启动对账后读取已原子发布的反馈。失败时保留原文件，重复消费由事件 ID 去重。
func (g *Gateway) Drain(ctx context.Context) error {
	dir := filepath.Join(g.root, "pending")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !strings.HasSuffix(entry.Name(), ".json") || entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		err := g.consume(ctx, path)
		switch {
		case err == nil:
			err = os.Remove(path)
		case errors.Is(err, agentflow.ErrRecovering):
			continue
		case errors.Is(err, agentflow.ErrInvalid), errors.Is(err, agentflow.ErrNotFound), errors.Is(err, agentflow.ErrConflict):
			name := rand.Text() + ".json"
			err = os.Rename(path, filepath.Join(g.root, "rejected", name))
			if err == nil {
				log.Printf("[AgentFlow] 离线反馈无效、过期或冲突，已隔离至 rejected/%s", name)
			}
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Start 先独占监听地址，再启动调度。监听异常退出和正常停机都取消调度，排空后释放独占权。
func (g *Gateway) Start(parent context.Context, resolve agentflow.DriverResolver, gate agentflow.SkillGate) (func() error, error) {
	l, err := listen()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	stopScheduler := g.store.StartScheduler(ctx, resolve, gate)
	done := make(chan struct{})
	var result error
	go func() {
		defer close(done)
		defer cancel()
		result = serve(ctx, l, g.Handle)
		if result != nil {
			log.Printf("[AgentFlow] 本机通信已停止，%v", result)
		}
	}()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := g.Drain(ctx); err != nil && ctx.Err() == nil {
					log.Print("[AgentFlow] 离线反馈尚未处理完毕，请检查编排目录和运行库")
				}
			}
		}
	}()
	return func() error {
		cancel()
		<-done
		<-drained
		return errors.Join(result, stopScheduler(), l.close())
	}, nil
}
