package proxycore

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"testing"
)

func TestConversationObservation_ImagesMultipartIsNotRejectedAsJSON(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", "gpt-image-2.6-sunburst"); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("prompt", "自然手绘橡树"); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("image[]", "reference.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte{137, 80, 78, 71, 13, 10, 26, 10}); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, _ := createProxyTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/images/edits", bytes.NewReader(body.Bytes()))
	ctx.Request.Header.Set("Content-Type", form.FormDataContentType())
	ctx.Request.Header.Set("Thread-Id", "image-job")
	identity, _, _, err := parseConversationObservation(ctx, "images", body.Bytes())
	if err != nil {
		t.Fatalf("图片编辑在渠道选择前被当成 JSON 拒绝：%v", err)
	}
	if identity.ThreadID != "image-job" {
		t.Fatalf("丢失请求头身份：%+v", identity)
	}
	if _, _, _, err := parseConversationObservation(ctx, "responses", body.Bytes()); err == nil {
		t.Fatal("对话入口仍须拒绝非法 JSON")
	}
}
