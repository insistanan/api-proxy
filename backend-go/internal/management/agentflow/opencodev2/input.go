package opencodev2

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

// CurrentInput 由受信服务读取。会话和工作区必须由接入通道绑定，不能从模型提案中取得。
type CurrentInput struct {
	SessionID, MessageID, PreviousIdle      string
	Workspace, Prompt, Model, ThinkingLevel string
	SelectedSkill                           bool
	Models                                  []agentflow.AgentModelOption
	Images                                  [][]byte
	MissingImages                           int
}

type attachment struct {
	MIME   string `json:"mime"`
	Data   string `json:"data"`
	URI    string `json:"uri"`
	Bytes  *int64 `json:"bytes"`
	Source struct {
		Type string `json:"type"`
	} `json:"source"`
}

type userMessage struct {
	ID     string       `json:"id"`
	Type   string       `json:"type"`
	Text   string       `json:"text"`
	Skills []skill      `json:"skills"`
	Files  []attachment `json:"files"`
}

var mediaRef = regexp.MustCompile(`^media:[0-9a-f]{64}$`)

// 只使用目标消息的附件字节或内容寻址引用，绝不打开 source.uri 指向的路径或网址。
func (d *Driver) preview(ctx context.Context, file attachment) ([]byte, error) {
	invalid := errors.New("原生图片内容或引用无效")
	if file.MIME != "image/png" && file.MIME != "image/jpeg" {
		return nil, invalid
	}
	var raw []byte
	if file.URI != "" {
		if file.Data != "" || !mediaRef.MatchString(file.URI) || file.Bytes != nil && (*file.Bytes < 1 || *file.Bytes > agentflow.MaxImageBytes) {
			return nil, invalid
		}
		hash := strings.TrimPrefix(file.URI, "media:")
		if err := d.request(ctx, http.MethodGet, "/api/experimental/media/"+hash, nil, &raw, agentflow.MaxImageBytes); err != nil {
			return nil, err
		}
		digest := sha256.Sum256(raw)
		if hex.EncodeToString(digest[:]) != hash || file.Bytes != nil && int64(len(raw)) != *file.Bytes {
			return nil, invalid
		}
	} else {
		if file.Data == "" || len(file.Data) > base64.StdEncoding.EncodedLen(agentflow.MaxImageBytes) {
			return nil, invalid
		}
		var err error
		raw, err = base64.StdEncoding.Strict().DecodeString(file.Data)
		if err != nil || len(raw) > agentflow.MaxImageBytes {
			return nil, invalid
		}
	}
	if http.DetectContentType(raw) != file.MIME {
		return nil, invalid
	}
	return raw, nil
}

func (d *Driver) previews(ctx context.Context, files []attachment, input *CurrentInput) {
	count := 0
	for _, file := range files {
		if !strings.HasPrefix(file.MIME, "image/") {
			continue
		}
		count++
		if count > 8 {
			input.MissingImages++
			continue
		}
		raw, err := d.preview(ctx, file)
		if err != nil {
			input.MissingImages++
			continue
		}
		input.Images = append(input.Images, raw)
	}
}

func active(s sessionInfo) bool {
	return s.Time.Busy != nil && (s.Time.Idle == nil || *s.Time.Busy > *s.Time.Idle)
}

func (d *Driver) currentMessage(ctx context.Context, id string) (userMessage, error) {
	var target string
	err := d.newestFirst(ctx, id, func(m marker) (bool, error) {
		switch m.Type {
		case "user":
			target = m.ID
			return true, nil
		case "assistant", "skill", "compaction", "system":
			return false, nil
		default:
			return false, errHistory
		}
	})
	if err != nil {
		return userMessage{}, err
	}
	if target == "" {
		return userMessage{}, errHistory
	}
	var response struct {
		Data userMessage `json:"data"`
	}
	if err := d.request(ctx, http.MethodGet, "/api/session/"+id+"/message/"+target, nil, &response, 128<<20); err != nil {
		return userMessage{}, err
	}
	m := response.Data
	if m.ID != target || m.Type != "user" || strings.TrimSpace(m.Text) == "" {
		return userMessage{}, errHistory
	}
	return m, nil
}

// Current 只接受最新且仍在执行的用户输入。历史记录只读取定位轮次所需的标记。
func (d *Driver) Current(ctx context.Context, id, workspace string) (CurrentInput, error) {
	var empty CurrentInput
	s, err := d.session(ctx, id, workspace)
	if err != nil {
		return empty, err
	}
	if !active(s) {
		return empty, errSession
	}
	m, err := d.currentMessage(ctx, id)
	if err != nil {
		return empty, err
	}
	skillID, err := d.loadedSkill(ctx, workspace)
	if err != nil {
		return empty, err
	}
	input := CurrentInput{SessionID: id, MessageID: m.ID, Workspace: s.Location.Directory, Prompt: m.Text,
		Model: s.Model.name(), ThinkingLevel: s.Model.level()}
	for _, selected := range m.Skills {
		if selected.Name == skillName {
			if selected.ID != skillID || input.SelectedSkill {
				return empty, errors.New("当前输入选择的编排技能与工作区加载的副本不一致")
			}
			input.SelectedSkill = true
		}
	}
	options, err := d.models(ctx, workspace)
	if err != nil {
		return empty, err
	}
	for _, option := range options {
		if !option.Enabled || !option.Capabilities.Tools {
			continue
		}
		model := agentflow.AgentModelOption{ID: option.ProviderID + "/" + option.ID}
		for _, variant := range option.Variants {
			model.ThinkingLevels = append(model.ThinkingLevels, variant.ID)
		}
		input.Models = append(input.Models, model)
	}
	d.previews(ctx, m.Files, &input)
	queue, err := d.inbox(ctx, id)
	if err != nil || len(queue) != 0 {
		return empty, errSession
	}
	b, err := d.locate(ctx, id, m.ID)
	if err != nil || b.end.ID != "" || b.changed || b.extra {
		return empty, errHistory
	}
	current, err := d.session(ctx, id, workspace)
	if err != nil || !active(current) || current.ProjectID != s.ProjectID || current.Time.Created != s.Time.Created || !current.Model.same(s.Model) {
		return empty, errSession
	}
	input.PreviousIdle = b.previous.ID
	return input, nil
}
