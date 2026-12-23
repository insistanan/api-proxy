package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/aisearch"
	"insistanan/api-proxy/internal/management/localembed"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/sensitive"
)

type Load func(context.Context, string) ([]aisearch.Item, error)
type Service struct {
	pending   []int64
	dirty     map[string]bool
	syncError string
	store     *aisearch.Store
	local     *localembed.Manager
	caller    *llmgate.Caller
	load      Load
	slots     chan struct{}
	mu        sync.Mutex
	cancel    context.CancelFunc
	job       Job
	stopped   bool
	wg        sync.WaitGroup
	syncMu    sync.Mutex
}
type Job struct {
	ID      string `json:"id"`
	Model   string `json:"model,omitempty"`
	Stage   string `json:"stage"`
	Current int64  `json:"current"`
	Total   int64  `json:"total"`
	Running bool   `json:"running"`
	Error   string `json:"error"`
}

func New(caller *llmgate.Caller, local *localembed.Manager, load Load) (*Service, error) {
	s := &Service{caller: caller, local: local, load: load, slots: make(chan struct{}, 4)}
	store, err := aisearch.Open(".config/search-index.db", s.embed)
	if err != nil {
		return nil, err
	}
	s.store = store
	return s, nil
}
func (s *Service) Close() error {
	s.mu.Lock()
	s.stopped = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return s.store.Close()
}
func (s *Service) embed(ctx context.Context, v aisearch.Source, texts []string, query bool) ([][]float32, error) {
	if v.Channel == "local" {
		vectors, _, err := s.local.Embed(ctx, v.Model, texts, query)
		return vectors, err
	}
	return s.caller.Embed(ctx, v.Channel, v.Model, v.Dimensions, texts)
}
func (s *Service) resolve(v *aisearch.Source) (*aisearch.Source, error) {
	if v == nil || v.Channel == "local" {
		models, err := s.local.Models()
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			if m.Installed && (v == nil || v.Model == m.ID) {
				return &aisearch.Source{Channel: "local", Name: "本地", Model: m.ID, Revision: m.Revision, Dimensions: m.Dimensions}, nil
			}
		}
		if v == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("所选本地模型未安装")
	}
	entry, ok, err := s.caller.CfgManager.FindChannelByIDForKind("embeddings", v.Channel)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("向量渠道已不存在")
	}
	up := &entry.Upstream
	requested := strings.TrimSpace(v.Requested)
	if requested == "" {
		requested = strings.TrimSpace(v.Model)
	}
	targets := config.ResolveUpstreamModelTargets(requested, up)
	if len(targets) == 0 {
		return nil, fmt.Errorf("请指定向量模型")
	}
	if targets[0].ChannelID != "" && targets[0].ChannelID != up.ID {
		return nil, fmt.Errorf("此映射指向其他渠道，请直接选择目标向量渠道")
	}
	if up.Status != config.ChannelStatusActive || !up.HasEnabledConnections() {
		return nil, fmt.Errorf("所选向量渠道不可用")
	}
	model := strings.TrimSpace(targets[0].Model)
	if model == "" || len(model) > 256 || strings.ContainsAny(model, "*?\n\r") {
		return nil, fmt.Errorf("请指定向量模型")
	}
	return &aisearch.Source{Channel: up.ID, Name: up.Name, Requested: requested, Model: model, Dimensions: up.EmbeddingsDimensions}, nil
}
func (s *Service) active(v aisearch.Settings) (*aisearch.Source, error) {
	if v.Disabled {
		return nil, nil
	}
	resolved, err := s.resolve(v.Source)
	if err == nil && v.Source != nil && v.Source.Key() != resolved.Key() {
		return nil, fmt.Errorf("所选渠道实际模型或版本已变化，请重新选择")
	}
	return resolved, err
}
func (s *Service) Register(api common.Router) {
	api.Post("/ai/search", common.Handle(s.search))
	api.With(common.NoStoreMiddleware).Get("/ai/library", common.Handle(s.status))
	api.Post("/ai/library", common.Handle(s.action))
	api.Post("/ai/refresh", common.Handle(s.refresh))
}
func (s *Service) status(c *common.Context) {
	ctx := c.Request.Context()
	if c.Query("storage") == "1" {
		bytes, err := s.local.RuntimeBytes(ctx)
		common.WriteJSON(c, 200, map[string]any{"runtimeBytes": bytes}, err, respondError)
		return
	}
	// 先取任务快照，避免安装刚结束却把旧模型清单与已完成状态一起返回，导致前端停止刷新。
	s.mu.Lock()
	job, syncError := s.job, s.syncError
	s.mu.Unlock()
	models, err := s.local.Models()
	if err != nil {
		respondError(c, err)
		return
	}
	prefs, err := s.store.Settings(ctx)
	if err != nil {
		respondError(c, err)
		return
	}
	counts, indexes, err := s.store.Overview(ctx)
	if err != nil {
		respondError(c, err)
		return
	}
	active, activeErr := s.active(prefs)
	var warning, key string
	if activeErr != nil {
		warning = activeErr.Error()
	} else if active != nil {
		key = active.Key()
	}
	channels := []map[string]any{}
	for _, up := range s.caller.CfgManager.GetConfig().EmbeddingsUpstream {
		if up.Status != config.ChannelStatusActive || !up.HasEnabledConnections() {
			continue
		}
		channels = append(channels, map[string]any{"id": up.ID, "name": up.Name, "models": config.ConfiguredModelOptions(&up), "dimensions": up.EmbeddingsDimensions})
	}
	warning = strings.TrimSpace(warning + " " + syncError)
	c.JSON(200, map[string]any{"models": models, "channels": channels, "indexes": indexes, "counts": counts, "settings": prefs, "source": active, "active": key, "warning": warning, "job": job, "modelRoot": s.local.Root()})
}

type action struct {
	Action   string `json:"action"`
	ID       string `json:"id"`
	Mirror   bool   `json:"mirror"`
	ids      []int64
	Settings aisearch.Settings `json:"settings"`
}

func (s *Service) action(c *common.Context) {
	var a action
	if !common.BindJSONOrError(c, &a, "请选择有效的搜索操作") {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Action == "cancel" {
		if s.cancel == nil || a.ID != s.job.ID {
			c.JSON(409, map[string]any{"error": "任务已结束或已切换"})
			return
		}
		s.pending = nil
		s.cancel()
		c.JSON(200, s.job)
		return
	}
	if s.stopped || s.job.Running {
		c.JSON(409, map[string]any{"error": "其他任务正在进行，请稍后再试"})
		return
	}
	ctx := c.Request.Context()
	prefs, err := s.store.Settings(ctx)
	if err != nil {
		respondError(c, err)
		return
	}
	if a.Settings.Revision != prefs.Revision {
		c.JSON(409, map[string]any{"error": "设置已变化，请刷新"})
		return
	}
	switch a.Action {
	case "save", "build":
		prefs = a.Settings
		if prefs.Disabled {
			prefs.Source = nil
		} else if prefs.Source != nil {
			prefs.Source, err = s.resolve(prefs.Source)
			if err != nil {
				respondError(c, err)
				return
			}
		}
		if prefs.ChannelID != "" {
			if err = config.ValidateGlobalAISettings(textSettings(prefs)); err != nil {
				respondError(c, err)
				return
			}
		}
		if err = s.store.Save(ctx, prefs); err != nil {
			respondError(c, err)
			return
		}
		prefs.Revision++
	case "partial":
		if err = s.local.RemovePartial(a.ID); err != nil {
			respondError(c, err)
			return
		}
		s.job = Job{Stage: "已清除未完成文件"}
		c.JSON(200, s.job)
		return
	case "delete", "uninstall":
		active, e := s.active(prefs)
		if e != nil {
			active = prefs.Source
		}
		deactivated := false
		if active != nil && (a.Action == "delete" && active.Key() == a.ID || a.Action == "uninstall" && active.Channel == "local" && a.ID == active.Model) {
			deactivated = true
			prefs.Disabled = true
			prefs.Source = nil
			if err = s.store.Save(ctx, prefs); err != nil {
				respondError(c, err)
				return
			}
		}
		if a.Action == "delete" {
			err = s.store.Delete(ctx, a.ID)
		} else {
			err = s.local.Remove(a.ID)
		}
		if err != nil {
			if deactivated {
				err = fmt.Errorf("已关闭向量搜索，删除失败：%w", err)
			}
			respondError(c, err)
			return
		}
		s.job = Job{Stage: "已删除"}
		c.JSON(200, s.job)
		return
	case "clean-runtime":
		if err = s.local.RemoveRuntime(); err != nil {
			respondError(c, fmt.Errorf("清理推理环境失败：%w", err))
			return
		}
		s.job = Job{Stage: "已清理"}
		c.JSON(200, s.job)
		return
	case "install", "full":
	default:
		c.JSON(400, map[string]any{"error": "未知操作"})
		return
	}
	s.startLocked(a, prefs)
	c.JSON(202, s.job)
}

type runStep uint8

const (
	runStepNone runStep = iota
	runStepModelInstalled
	runStepModelEnabled
)

func unfinishedStage(actionName string, completed runStep, cancelled bool) string {
	outcome := "失败"
	if cancelled {
		outcome = "已取消"
	}
	switch actionName {
	case "save", "build":
		return "设置已保存，索引更新" + outcome
	case "install":
		switch completed {
		case runStepModelEnabled:
			return "已启用模型，索引更新" + outcome
		case runStepModelInstalled:
			return "已安装模型，启用" + outcome
		default:
			return "模型安装" + outcome
		}
	case "incremental":
		return "增量索引更新" + outcome
	default:
		return "索引重建" + outcome
	}
}

func (s *Service) startLocked(a action, prefs aisearch.Settings) {
	ctx, cancel := context.WithCancel(context.Background())
	s.pending = nil
	s.cancel = cancel
	s.job = Job{ID: rand.Text(), Stage: "准备中", Running: true}
	if a.Action == "install" {
		s.job.Model = a.ID
		s.job.Stage = "准备下载 " + a.ID
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		report := func(stage string, n, t int64) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.job.Stage, s.job.Current, s.job.Total = stage, n, t
		}
		completed, err := s.run(ctx, a, prefs, report)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancel = nil
		s.job.Running = false
		if err != nil {
			s.pending = nil
			cancelled := ctx.Err() != nil && errors.Is(err, context.Canceled)
			s.job.Stage = unfinishedStage(a.Action, completed, cancelled)
			if !cancelled {
				s.job.Error = sensitive.RedactAuditText(err.Error())
			}
		} else {
			s.job.Stage = "已完成"
			if len(s.pending) > 0 && !s.stopped {
				s.scheduleLocked()
			}
		}
	}()
}
func (s *Service) run(ctx context.Context, a action, prefs aisearch.Settings, report localembed.Progress) (runStep, error) {
	completed := runStepNone
	if a.Action == "install" {
		if err := s.local.Install(ctx, a.ID, a.Mirror, report); err != nil {
			return completed, err
		}
		completed = runStepModelInstalled
		src, err := s.resolve(&aisearch.Source{Channel: "local", Model: a.ID})
		if err != nil {
			return completed, err
		}
		prefs.Source = src
		prefs.Disabled = false
		if err = s.store.Save(ctx, prefs); err != nil {
			return completed, fmt.Errorf("模型已安装，启用失败：%w", err)
		}
		completed = runStepModelEnabled
		report("模型已启用", 0, 0)
	}
	if a.Action != "incremental" {
		report("更新全文索引", 0, 0)
		for _, scope := range []string{"Skills", "提示词", "备忘录"} {
			if _, err := s.sync(ctx, scope, nil, a.Action == "full"); err != nil {
				return completed, err
			}
		}
		if a.Action == "full" {
			s.syncMu.Lock()
			defer s.syncMu.Unlock()
			return completed, s.store.RebuildMCP(ctx)
		}
	}
	src, err := s.active(prefs)
	if err != nil || src == nil {
		return completed, err
	}
	return completed, s.store.Build(ctx, *src, a.Action == "build", func(n, t int) { report("向量索引 · "+src.Name+" / "+src.Model, int64(n), int64(t)) }, a.ids...)
}
func (s *Service) sync(ctx context.Context, scope string, items []aisearch.Item, force bool) ([]int64, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if scope != "MCP" {
		var err error
		items, err = s.load(ctx, scope)
		if err != nil {
			return nil, err
		}
	}
	for i := range items {
		d := &items[i]
		d.Title = sensitive.RedactAuditText(d.Title)
		d.Content = sensitive.RedactAuditText(d.Content)
		d.Group = sensitive.RedactAuditText(d.Group)
		d.Category = sensitive.RedactAuditText(d.Category)
		for j, t := range d.Tags {
			d.Tags[j] = sensitive.RedactAuditText(t)
		}
	}
	ids, err := s.store.Sync(ctx, scope, items, force)
	if err == nil {
		s.mu.Lock()
		if strings.HasPrefix(s.syncError, scope+" ") {
			s.syncError = ""
		}
		s.mu.Unlock()
	}
	return ids, err
}
func (s *Service) refresh(c *common.Context) {
	var req aisearch.Request
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	if !common.BindJSONOrError(c, &req, "无法更新搜索目录") {
		return
	}
	if req.Scope == "MCP" && (req.Items == nil || len(req.Items) > 2000) {
		c.JSON(400, map[string]any{"error": "请提供 MCP 条目列表，最多 2000 项"})
		return
	}
	if err := s.update(c.Request.Context(), req.Scope, req.Items); err != nil {
		respondError(c, err)
		return
	}

	c.JSON(200, map[string]any{"ok": true})
}
func textSettings(p aisearch.Settings) config.GlobalAISettings {
	return config.GlobalAISettings{Enabled: true, Protocol: p.Protocol, ChannelID: p.ChannelID, Model: p.Model}
}

func (s *Service) resolveTextAI(prefs aisearch.Settings) (config.GlobalAISettings, bool) {
	if s.caller == nil || s.caller.CfgManager == nil {
		return config.GlobalAISettings{}, false
	}
	if strings.TrimSpace(prefs.ChannelID) != "" {
		return textSettings(prefs), true
	}
	global := s.caller.CfgManager.GetGlobalAISettings()
	if !global.Enabled || strings.TrimSpace(global.ChannelID) == "" {
		return config.GlobalAISettings{}, false
	}
	return global, true
}

func (s *Service) search(c *common.Context) {
	var req aisearch.Request
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	if !common.BindJSONOrError(c, &req, "无效的搜索参数") {
		return
	}
	req.Query = sensitive.RedactAuditText(strings.TrimSpace(req.Query))
	if req.Query == "" || utf8.RuneCountInString(req.Query) > 4000 {
		c.JSON(400, map[string]any{"error": "搜索内容应为 1 至 4000 字"})
		return
	}
	switch req.Scope {
	case "Skills", "提示词", "备忘录", "MCP":
	default:
		c.JSON(400, map[string]any{"error": "不支持该搜索范围"})
		return
	}
	mode := req.Mode
	if mode == "" {
		mode = "smart"
	}
	switch mode {
	case "keyword", "smart", "expand", "deep":
		req.Mode = mode
	default:
		c.JSON(400, map[string]any{"error": "不支持该搜索模式"})
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		c.JSON(429, map[string]any{"error": "请稍后再搜索"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	prefs, err := s.store.Settings(ctx)
	if err != nil {
		respondError(c, err)
		return
	}
	var src *aisearch.Source
	var warning string
	if req.Mode == "smart" {
		src, err = s.active(prefs)
		if err != nil {
			warning = err.Error()
		}
	}
	var call aisearch.Call
	if global, ok := s.resolveTextAI(prefs); ok {
		// 仅经由 llmgate 调用已配置的文本模型，绝不调用联网 search 协议。
		call = func(ctx context.Context, system, input string) (string, error) {
			result, err := s.caller.CallGlobal(ctx, global, llmgate.Prompt{
				System:    system,
				Messages:  []llmgate.PromptMessage{{Role: "user", Content: input}},
				Metadata:  llmgate.CallMetadata{APIType: "ai_search"},
				MaxTokens: 1024,
				Stream:    true,
			})
			if err != nil {
				return "", err
			}
			if result.StopReason == "max_tokens" {
				return "", fmt.Errorf("AI 搜索输出被截断，请换用其他模型")
			}
			return result.Text, nil
		}
	}
	response, err := s.store.Rank(ctx, req, src, call)
	if warning != "" {
		if response.Warning != "" {
			response.Warning = warning + " " + response.Warning
		} else {
			response.Warning = warning
		}
	}
	response.Warning = sensitive.RedactAuditText(response.Warning)
	common.WriteJSON(c, 200, response, err, respondError)
}
func respondError(c *common.Context, err error) {
	c.JSON(502, map[string]any{"error": sensitive.RedactAuditText(err.Error())})
}

func Channels(caller *llmgate.Caller) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if caller == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "全局 AI 服务未初始化"})
			return
		}
		options, err := caller.ConfiguredTextChannelOptions(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, options, err, respondError)
	})
}
