package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func setupImagesAuditPipeline(t *testing.T, mode string) (*Pipeline, *sensitive.BlockedStore, *sensitive.MappingStore) {
	t.Helper()
	return setupAuditPipeline(t, mode, nil)
}

func setupAuditPipeline(t *testing.T, mode string, configure func(*config.ContentSafetyConfig)) (*Pipeline, *sensitive.BlockedStore, *sensitive.MappingStore) {
	t.Helper()
	dir := t.TempDir()
	cfgManager, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfgManager.Close()) })

	settings := cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = mode
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRuleEmail}
	if configure != nil {
		configure(&settings.ContentSafety)
	}
	require.NoError(t, cfgManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))

	blockedStore, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = blockedStore.Close() })

	mappingStore, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mappingStore.Close() })

	return NewContentSafetyPipelineWithMappingStore(cfgManager, blockedStore, nil, mappingStore), blockedStore, mappingStore
}

func buildImagesMultipartRequest(t *testing.T, prompt string, imageBytes []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	require.NoError(t, writer.WriteField("model", "gpt-image-1"))
	require.NoError(t, writer.WriteField("prompt", prompt))
	fileHeader := make(textproto.MIMEHeader)
	fileHeader.Set("Content-Disposition", `form-data; name="image"; filename="source.png"`)
	fileHeader.Set("Content-Type", "image/png")
	filePart, err := writer.CreatePart(fileHeader)
	require.NoError(t, err)
	_, err = filePart.Write(imageBytes)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestImagesAudit_JSONMaskBlockNoHitAndStorageFailure(t *testing.T) {
	t.Run("脱敏写入 images 审计与映射引用并支持分组", func(t *testing.T) {
		p, blockedStore, mappingStore := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{
			APIType:        "images",
			RequestID:      "req-img-json-mask",
			ConversationID: "conv-img-json",
			RedactionScope: "scope-img-json",
		})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"draw card for alice@example.org"}`))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images"))

		out, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NotContains(t, string(out), "alice@example.org")
		require.Contains(t, string(out), "MASKED_EMAIL_")

		page, err := blockedStore.List(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 1, page.Total)
		require.Len(t, page.Logs, 1)
		entry := page.Logs[0]
		require.Equal(t, "images", entry.APIType)
		require.Equal(t, "conv-img-json", entry.ConversationID)
		require.True(t, entry.CanReveal)
		require.True(t, strings.HasPrefix(entry.MaskRef, "MASKED_EMAIL_"))
		require.Equal(t, sensitive.BlockedLogStageRequest, entry.Stage)
		require.Equal(t, sensitive.BlockedLogActionMasked, entry.ActualAction)
		require.Equal(t, sensitive.MaskRefKindMask, entry.MaskRefKind)
		require.NotContains(t, entry.PromptSnippet, "alice@example.org")

		lookup, err := mappingStore.LookupRevealRef(entry.MaskRef)
		require.NoError(t, err)
		require.True(t, lookup.Found)
		require.Equal(t, "alice@example.org", lookup.Original)

		grouped, err := blockedStore.ListGrouped(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 1, grouped.TotalGroups)
		require.Equal(t, []string{"images"}, grouped.Groups[0].APITypes)
	})

	t.Run("阻断写入 images 审计与独立审计引用", func(t *testing.T) {
		p, blockedStore, mappingStore := setupImagesAuditPipeline(t, config.ContentSafetyModeBlock)
		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{
			APIType:        "images",
			RequestID:      "req-img-json-block",
			ConversationID: "conv-img-block",
		})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"draw card for alice@example.org"}`))
		req.Header.Set("Content-Type", "application/json")
		err := RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images")
		var safetyErr *ContentSafetyError
		require.ErrorAs(t, err, &safetyErr)

		page, err := blockedStore.List(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 1, page.Total)
		entry := page.Logs[0]
		require.Equal(t, "images", entry.APIType)
		require.Equal(t, "conv-img-block", entry.ConversationID)
		require.True(t, entry.CanReveal)
		require.True(t, strings.HasPrefix(entry.MaskRef, "AUDIT_"))

		lookup, err := mappingStore.LookupRevealRef(entry.MaskRef)
		require.NoError(t, err)
		require.True(t, lookup.Found)
		require.Equal(t, "alice@example.org", lookup.Original)
	})

	t.Run("无命中不写入审计且存储关闭时仍放行", func(t *testing.T) {
		p, blockedStore, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		require.NoError(t, blockedStore.Close())

		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{APIType: "images", RequestID: "req-img-nohit"})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"a red apple on a wooden table"}`))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images"))
	})

	t.Run("命中后审计存储失败显式传播错误", func(t *testing.T) {
		p, blockedStore, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		require.NoError(t, blockedStore.Close())

		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{APIType: "images", RequestID: "req-img-store-fail", RedactionScope: "scope-fail"})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-1","prompt":"contact alice@example.org"}`))
		req.Header.Set("Content-Type", "application/json")
		err := RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images")
		require.Error(t, err)
		var safetyErr *ContentSafetyError
		require.False(t, errors.As(err, &safetyErr), "审计写库失败不应伪装成策略拦截错误")
	})
}

func TestImagesAudit_MultipartFieldNamesStayPrivateAndDistinct(t *testing.T) {
	p, logs, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "images", ConversationID: "conv-form", RedactionScope: "scope-form"})
	defer ClearAttachedSensitiveData(c)

	const email = "person@example.org"
	for _, field := range []string{"text[1234]", "text[5678]"} {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		require.NoError(t, writer.WriteField(field, email))
		require.NoError(t, writer.Close())
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &buf)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "images"))
		out, ok := PreparedRequestBody(req)
		require.True(t, ok)
		boundary, ok := codec.MultipartBoundary(req.Header.Get("Content-Type"))
		require.True(t, ok)
		parts, err := codec.ParseMultipartParts(out, boundary)
		require.NoError(t, err)
		require.Len(t, parts, 1)
		require.Equal(t, field, parts[0].FormName)
		require.Contains(t, string(parts[0].Content), "MASKED_EMAIL_")
		require.NotContains(t, string(parts[0].Content), email)
	}
	page, err := logs.List(t.Context(), sensitive.BlockedLogListOptions{})
	require.NoError(t, err)
	require.Len(t, page.Logs, 2, "同一部件序号、同一原文、不同字段名不能合并")
	for _, row := range page.Logs {
		require.Contains(t, row.PromptSnippet, "path=[字段已隐藏]")
		require.NotContains(t, row.PromptSnippet, "text[")
		require.NotContains(t, row.PromptSnippet, email)
		require.EqualValues(t, 1, row.HitCount)
	}
}

func TestImagesAudit_MultipartMaskBlockNoHitAndStorageFailure(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 0xff, 0xfe}

	t.Run("multipart 编辑脱敏保留文件内容并记录 images 审计", func(t *testing.T) {
		p, blockedStore, mappingStore := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{
			APIType:        "images",
			RequestID:      "req-img-mp-mask",
			ConversationID: "conv-img-mp",
			RedactionScope: "scope-img-mp",
		})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := buildImagesMultipartRequest(t, "edit banner for alice@example.org", pngBytes)
		originalType := req.Header.Get("Content-Type")
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", "images"))

		require.NotEqual(t, originalType, req.Header.Get("Content-Type"))
		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		require.NoError(t, err)
		out, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.EqualValues(t, len(out), req.ContentLength)
		parts, err := codec.ParseMultipartParts(out, params["boundary"])
		require.NoError(t, err)

		var promptText string
		var gotFile []byte
		for _, part := range parts {
			if part.FormName == "prompt" {
				promptText = string(part.Content)
			}
			if part.FormName == "image" {
				gotFile = part.Content
			}
		}
		require.Contains(t, promptText, "MASKED_EMAIL_")
		require.NotContains(t, promptText, "alice@example.org")
		require.Equal(t, pngBytes, gotFile, "图片二进制文件内容必须保持逐字节不变")

		page, err := blockedStore.List(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 1, page.Total)
		require.Equal(t, "images", page.Logs[0].APIType)
		require.Equal(t, "conv-img-mp", page.Logs[0].ConversationID)
		require.True(t, page.Logs[0].CanReveal)

		lookup, err := mappingStore.LookupRevealRef(page.Logs[0].MaskRef)
		require.NoError(t, err)
		require.True(t, lookup.Found)
		require.Equal(t, "alice@example.org", lookup.Original)
	})

	t.Run("multipart 编辑阻断写入 images 审计与独立引用", func(t *testing.T) {
		p, blockedStore, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeBlock)
		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{
			APIType:        "images",
			RequestID:      "req-img-mp-block",
			ConversationID: "conv-img-mp-block",
		})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := buildImagesMultipartRequest(t, "edit banner for alice@example.org", pngBytes)
		err := RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images")
		var safetyErr *ContentSafetyError
		require.ErrorAs(t, err, &safetyErr)

		page, err := blockedStore.List(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 1, page.Total)
		require.Equal(t, "images", page.Logs[0].APIType)
		require.True(t, strings.HasPrefix(page.Logs[0].MaskRef, "AUDIT_"))
	})

	t.Run("multipart 无命中保持原文件内容且不写审计", func(t *testing.T) {
		p, blockedStore, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{APIType: "images", RequestID: "req-img-mp-nohit"})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := buildImagesMultipartRequest(t, "soft sunrise over mountains", pngBytes)
		require.NoError(t, RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images"))

		page, err := blockedStore.List(context.Background(), sensitive.BlockedLogListOptions{APIType: "images"})
		require.NoError(t, err)
		require.EqualValues(t, 0, page.Total)
	})

	t.Run("multipart 命中时审计写库失败显式报错", func(t *testing.T) {
		p, blockedStore, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
		require.NoError(t, blockedStore.Close())

		binding := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(binding, p, HookContext{APIType: "images", RequestID: "req-img-mp-fail", RedactionScope: "scope-mp-fail"})
		t.Cleanup(func() { ClearAttachedSensitiveData(binding) })

		req := buildImagesMultipartRequest(t, "edit banner for alice@example.org", pngBytes)
		err := RunAttachedPreRequestHooks(context.Background(), binding, req, "primary", "images")
		require.Error(t, err)
	})
}
