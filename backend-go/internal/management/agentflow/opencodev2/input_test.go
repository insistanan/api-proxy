package opencodev2

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestCurrentInputMediaAndSkill(t *testing.T) {
	workspace := t.TempDir()
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(pic.Bytes()))
	badHash := fmt.Sprintf("%x", sha256.Sum256([]byte("different")))
	inline := base64.StdEncoding.EncodeToString(pic.Bytes())
	size, wrong, large := int64(pic.Len()), int64(pic.Len()+1), int64(agentflow.MaxImageBytes+1)
	files := []attachment{
		{MIME: "text/plain"},
		{MIME: "image/png", URI: "media:" + hash, Bytes: &size},
		{MIME: "image/png", Data: inline},
		{MIME: "image/png", URI: "media:" + badHash},
		{MIME: "image/png", URI: "media:" + hash, Bytes: &wrong},
		{MIME: "image/png", URI: "https://example.invalid/image"},
		{MIME: "image/png", URI: "media:" + hash, Bytes: &large},
		{MIME: "image/jpeg", Data: inline},
		{MIME: "image/png", URI: "media:" + hash, Data: inline},
		{MIME: "image/png", URI: "media:" + hash},
	}
	var reads atomic.Int32
	var changed atomic.Bool
	d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("读取当前输入触发了写请求")
		}
		loc := location{workspace}
		switch r.URL.Path {
		case "/api/session/ses_test":
			s := mockSession(workspace)
			s.Time.Busy = &s.Time.Updated
			respond(t, w, map[string]any{"data": s})
		case "/api/session/ses_test/inbox":
			respond(t, w, map[string]any{"data": []inboxItem{}})
		case "/api/session/ses_test/message":
			if r.Header.Get("X-OpenCode-Capabilities") != "experimental-media-uri" {
				t.Error("历史分页没有请求媒体引用")
			}
			items := []marker{
				{ID: "msg_a", Type: "assistant"}, mockInstruction(t, "msg_instruction"),
				{ID: "msg_target", Type: "user"}, {ID: "msg_old", Type: "idle", Outcome: "succeeded"},
			}
			respond(t, w, map[string]any{"data": items, "cursor": map[string]any{}})
		case "/api/session/ses_test/message/msg_target":
			if r.Header.Get("X-OpenCode-Capabilities") != "experimental-media-uri" {
				t.Error("单条输入没有请求媒体引用")
			}
			selected := skill{ID: "enabled", Name: skillName}
			if changed.Load() {
				selected.ID = "other"
			}
			respond(t, w, map[string]any{"data": userMessage{ID: "msg_target", Type: "user", Text: "处理图片", Skills: []skill{selected}, Files: files}})
		case "/api/skill":
			loaded := skill{ID: "enabled", Name: skillName, Path: filepath.Join(workspace, "enabled", "SKILL.md")}
			respond(t, w, map[string]any{"location": loc, "data": []skill{loaded}})
		case "/api/model":
			respond(t, w, map[string]any{"location": loc, "data": []any{map[string]any{
				"id": "chat", "providerID": "example", "enabled": true,
				"capabilities": map[string]bool{"tools": true}, "variants": []any{map[string]string{"id": "high"}},
			}}})
		case "/api/experimental/media/" + hash, "/api/experimental/media/" + badHash:
			reads.Add(1)
			if _, err := w.Write(pic.Bytes()); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("意外的读取路径 %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	got, err := d.Current(t.Context(), "ses_test", workspace)
	if err != nil || !got.SelectedSkill || got.PreviousIdle != "msg_old" || got.Prompt != "处理图片" ||
		got.MessageID != "msg_target" || got.Model != "example/chat" || got.ThinkingLevel != "high" || len(got.Models) != 1 {
		t.Fatalf("当前输入或能力读取有误，%v", err)
	}
	if reads.Load() != 3 || got.MissingImages != 7 || len(got.Images) != 2 ||
		!bytes.Equal(got.Images[0], pic.Bytes()) || !bytes.Equal(got.Images[1], pic.Bytes()) {
		t.Fatalf("预览读取次数 %d，成功 %d，缺失 %d", reads.Load(), len(got.Images), got.MissingImages)
	}
	changed.Store(true)
	if _, err := d.Current(t.Context(), "ses_test", workspace); err == nil || reads.Load() != 3 {
		t.Fatal("技能身份不符时仍接受了输入或读取了媒体")
	}
}
