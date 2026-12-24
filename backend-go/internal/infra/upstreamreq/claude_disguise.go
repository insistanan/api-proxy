package upstreamreq

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	claudeCodeFingerprintSalt = "59cf53e54c78"
	claudeCodeBillingPrefix   = "x-anthropic-billing-header:"
)

var (
	claudeCodeUserAgentPattern    = regexp.MustCompile(`(?i)^claude-cli/\d+\.\d+\.\d+`)
	legacyClaudeCodeUserIDPattern = regexp.MustCompile(
		`^user_[a-fA-F0-9]{64}_account_[a-fA-F0-9-]*_session_[a-fA-F0-9-]{36}$`,
	)
	claudeCodeRequiredBetas = []string{
		"claude-code-20250219",
		"oauth-2025-04-20",
		"interleaved-thinking-2025-05-14",
	}
)

type claudeCodeMetadataUserID struct {
	DeviceID    string `json:"device_id"`
	AccountUUID string `json:"account_uuid"`
	SessionID   string `json:"session_id"`
}

func isClaudeCodeUserAgent(userAgent string) bool {
	return claudeCodeUserAgentPattern.MatchString(strings.TrimSpace(userAgent))
}

func mergeClaudeCodeBetaHeaders(existingHeaderValues []string) string {
	mergedBetaValues := make([]string, 0, len(existingHeaderValues)+len(claudeCodeRequiredBetas))
	seenBetaValues := make(map[string]struct{})

	appendUniqueBetaValues := func(headerValue string) {
		for _, betaValue := range strings.Split(headerValue, ",") {
			trimmedBetaValue := strings.TrimSpace(betaValue)
			if trimmedBetaValue == "" {
				continue
			}

			normalizedBetaValue := strings.ToLower(trimmedBetaValue)
			if _, alreadyAdded := seenBetaValues[normalizedBetaValue]; alreadyAdded {
				continue
			}

			seenBetaValues[normalizedBetaValue] = struct{}{}
			mergedBetaValues = append(mergedBetaValues, trimmedBetaValue)
		}
	}

	for _, existingHeaderValue := range existingHeaderValues {
		appendUniqueBetaValues(existingHeaderValue)
	}
	for _, requiredBetaValue := range claudeCodeRequiredBetas {
		appendUniqueBetaValues(requiredBetaValue)
	}

	return strings.Join(mergedBetaValues, ",")
}

// ApplyClaudeCodeBodyDisguise 补齐严格 Claude Code 网关用于识别客户端的请求体特征。
// 原有 system 和 metadata 内容会被保留，仅在缺少计费标记或合法 user_id 时补充。
// 仅按需读取并局部改写顶层 system/metadata，不反序列化 messages 和 tools。
func ApplyClaudeCodeBodyDisguise(bodyBytes []byte, sessionID string) []byte {
	return applyClaudeCodeBodyDisguiseWithVersion(bodyBytes, sessionID, CurrentDisguiseSnapshot().VersionsSnapshot().EffectiveClaude)
}

func applyClaudeCodeBodyDisguiseWithVersion(bodyBytes []byte, sessionID, version string) []byte {
	if len(bodyBytes) == 0 {
		return bodyBytes
	}
	editor, err := codec.ParseRawObject(bodyBytes)
	if err != nil {
		return bodyBytes
	}
	applyClaudeCodeBodyDisguiseEditorWithVersion(editor, sessionID, version)
	return editor.Bytes()
}

// ApplyClaudeCodeBodyDisguiseEditor 在已解析的顶层 RawObjectEditor 上原地应用 Claude Code 伪装。
func ApplyClaudeCodeBodyDisguiseEditor(editor *codec.RawObjectEditor, sessionID string) {
	applyClaudeCodeBodyDisguiseEditorWithVersion(editor, sessionID, CurrentDisguiseSnapshot().VersionsSnapshot().EffectiveClaude)
}

func applyClaudeCodeBodyDisguiseEditorWithVersion(editor *codec.RawObjectEditor, sessionID, version string) {
	if editor == nil {
		return
	}
	if sessionID == "" {
		sessionID = fallbackDisguiseSessionID
	}
	ensureClaudeCodeBillingSystemBlockEditor(editor, version)
	ensureClaudeCodeMetadataUserIDEditor(editor, sessionID)
}

func ensureClaudeCodeBillingSystemBlockEditor(editor *codec.RawObjectEditor, version string) {
	existingSystem, hasSystem := editor.Get("system")
	if hasSystem && existingSystem.IsArray() && hasClaudeCodeBillingSystemBlockGJSON(existingSystem) {
		return
	}

	billingBlockBytes, err := codec.MarshalJSONNoEscape(map[string]interface{}{
		"type": "text",
		"text": buildClaudeCodeBillingTextFromEditor(editor, version),
	})
	if err != nil {
		return
	}

	switch {
	case !hasSystem || existingSystem.Type == gjson.Null:
		var buf bytes.Buffer
		buf.Grow(len(billingBlockBytes) + 2)
		buf.WriteByte('[')
		buf.Write(billingBlockBytes)
		buf.WriteByte(']')
		editor.SetRaw("system", buf.Bytes())
	case existingSystem.IsArray():
		raw := strings.TrimSpace(existingSystem.Raw)
		hasElem := false
		existingSystem.ForEach(func(_, _ gjson.Result) bool {
			hasElem = true
			return false
		})
		var buf bytes.Buffer
		if !hasElem {
			buf.Grow(len(billingBlockBytes) + 2)
			buf.WriteByte('[')
			buf.Write(billingBlockBytes)
			buf.WriteByte(']')
		} else {
			openIdx := strings.IndexByte(raw, '[')
			if openIdx < 0 {
				return
			}
			buf.Grow(len(raw) + len(billingBlockBytes) + 2)
			buf.WriteByte('[')
			buf.Write(billingBlockBytes)
			buf.WriteByte(',')
			buf.WriteString(raw[openIdx+1:])
		}
		editor.SetRaw("system", buf.Bytes())
	case existingSystem.Type == gjson.String:
		text := existingSystem.String()
		var buf bytes.Buffer
		if text == "" {
			buf.Grow(len(billingBlockBytes) + 2)
			buf.WriteByte('[')
			buf.Write(billingBlockBytes)
			buf.WriteByte(']')
		} else {
			origBlock, err := codec.MarshalJSONNoEscape(map[string]interface{}{
				"type": "text",
				"text": text,
			})
			if err != nil {
				return
			}
			buf.Grow(len(billingBlockBytes) + len(origBlock) + 3)
			buf.WriteByte('[')
			buf.Write(billingBlockBytes)
			buf.WriteByte(',')
			buf.Write(origBlock)
			buf.WriteByte(']')
		}
		editor.SetRaw("system", buf.Bytes())
	default:
		// 非标准 system 类型交由上游按原有行为校验，避免伪装逻辑静默丢弃用户内容。
		return
	}
}

func hasClaudeCodeBillingSystemBlockGJSON(systemValue gjson.Result) bool {
	found := false
	systemValue.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			return true
		}
		textField := item.Get("text")
		if textField.Type == gjson.String {
			textValue := textField.String()
			if strings.HasPrefix(textValue, claudeCodeBillingPrefix) && strings.Contains(textValue, "cc_entrypoint=") {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func buildClaudeCodeBillingTextFromEditor(editor *codec.RawObjectEditor, version string) string {
	fingerprint := computeClaudeCodeFingerprintFromEditor(editor, version)
	return fmt.Sprintf(
		"%s cc_version=%s.%s; cc_entrypoint=cli;",
		claudeCodeBillingPrefix,
		version,
		fingerprint,
	)
}

func computeClaudeCodeFingerprintFromEditor(editor *codec.RawObjectEditor, version string) string {
	firstUserText := extractFirstClaudeCodeUserTextFromEditor(editor)
	fingerprintCharacters := [3]byte{'0', '0', '0'}
	characterIndices := [3]int{4, 7, 20}

	for characterPosition, characterIndex := range characterIndices {
		if characterIndex < len(firstUserText) {
			fingerprintCharacters[characterPosition] = firstUserText[characterIndex]
		}
	}

	fingerprintDigest := sha256.Sum256([]byte(
		claudeCodeFingerprintSalt + string(fingerprintCharacters[:]) + version,
	))
	return hex.EncodeToString(fingerprintDigest[:])[:3]
}

func extractFirstClaudeCodeUserTextFromEditor(editor *codec.RawObjectEditor) string {
	messages, hasMessages := editor.Get("messages")
	if !hasMessages || !messages.IsArray() {
		return ""
	}
	var firstText string
	messages.ForEach(func(_, msg gjson.Result) bool {
		if !msg.IsObject() {
			return true
		}
		role := msg.Get("role")
		if role.Type != gjson.String || role.String() != "user" {
			return true
		}
		content := msg.Get("content")
		switch {
		case content.Type == gjson.String:
			firstText = content.String()
		case content.IsArray():
			content.ForEach(func(_, block gjson.Result) bool {
				if !block.IsObject() {
					return true
				}
				if t := block.Get("type"); t.Type != gjson.String || t.String() != "text" {
					return true
				}
				if textVal := block.Get("text"); textVal.Type == gjson.String {
					firstText = textVal.String()
					return false
				}
				return true
			})
		}
		return false
	})
	return firstText
}

func ensureClaudeCodeMetadataUserIDEditor(editor *codec.RawObjectEditor, sessionID string) {
	existingMeta, hasMeta := editor.Get("metadata")
	var metadata map[string]interface{}
	if hasMeta && existingMeta.IsObject() {
		if existingUID := existingMeta.Get("user_id"); existingUID.Type == gjson.String && isValidClaudeCodeMetadataUserID(existingUID.String()) {
			return
		}
		dec := json.NewDecoder(strings.NewReader(existingMeta.Raw))
		dec.UseNumber()
		if err := dec.Decode(&metadata); err != nil || metadata == nil {
			metadata = make(map[string]interface{}, 1)
		}
	} else {
		metadata = make(map[string]interface{}, 1)
	}

	deviceIDDigest := sha256.Sum256([]byte("api-proxy:" + sessionID))
	metadataUserIDBytes, err := json.Marshal(claudeCodeMetadataUserID{
		DeviceID:    hex.EncodeToString(deviceIDDigest[:]),
		AccountUUID: "",
		SessionID:   sessionID,
	})
	if err != nil {
		return
	}

	metadata["user_id"] = string(metadataUserIDBytes)
	encoded, err := codec.MarshalJSONNoEscape(metadata)
	if err != nil {
		return
	}
	editor.SetRaw("metadata", encoded)
}

func isValidClaudeCodeMetadataUserID(userID string) bool {
	trimmedUserID := strings.TrimSpace(userID)
	if trimmedUserID == "" {
		return false
	}

	if strings.HasPrefix(trimmedUserID, "{") {
		var parsedUserID claudeCodeMetadataUserID
		if err := json.Unmarshal([]byte(trimmedUserID), &parsedUserID); err != nil {
			return false
		}
		return parsedUserID.DeviceID != "" && parsedUserID.SessionID != ""
	}

	return legacyClaudeCodeUserIDPattern.MatchString(trimmedUserID)
}
