// Codex 模型目录与 config.toml 的同步；保持根键修改和目录清理语义。
package clients

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"insistanan/api-proxy/internal/clients/filetxn"
)

// setCodexDefaultModel 将 config.toml 根级 model / model_catalog_json / model_reasoning_effort / service_tier
// 指向目标模型。状态机：
//   - 目标在 catalog 中：正常写入；顺带补齐缺失的内置条目（替换语义下不补则内置模型失效）
//   - 目标是内置模型且 catalog 非空：把内置条目并入 catalog 后写入
//   - 目标是内置模型且 catalog 为空：只写 model 键并移除 model_catalog_json（Codex 直接用内置清单）
func setCodexDefaultModel(ctx context.Context, configPath, modelsPath, slug, reasoningEffort string, clearReasoningEffort bool, serviceTier string, clearServiceTier bool, revision string) error {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return err
	}
	builtin, builtinErr := loadCodexBuiltinCatalog(ctx, true)

	catalogChanged := false
	meta, findErr := catalog.findModel(slug)
	switch {
	case findErr == nil:
		if builtinErr == nil {
			catalogChanged = catalog.syncBuiltinEntries(builtin)
			if catalogChanged {
				if syncedMeta, err := catalog.findModel(slug); err == nil {
					meta = syncedMeta
				}
			}
		}
	case builtinErr != nil:
		return findErr
	case !builtin.has(slug):
		return newCodexInputError("模型 %s 不存在", slug)
	case len(catalog.entries) == 0:
		if meta, findErr = builtin.entryMeta(slug); findErr != nil {
			return findErr
		}
	default:
		catalogChanged = catalog.syncBuiltinEntries(builtin)
		if meta, findErr = catalog.findModel(slug); findErr != nil {
			return findErr
		}
	}
	needFast := codexIsFastTierID(serviceTier) && !meta.supportsFast()
	needPersistent := reasoningEffort == codexPersistentEffort && !meta.supportsPersistent()
	if needFast || needPersistent {
		if len(catalog.entries) == 0 {
			if builtinErr != nil {
				return fmt.Errorf("获取 Codex 内置模型清单失败: %w", builtinErr)
			}
			catalog.syncBuiltinEntries(builtin)
			catalogChanged = true
		}
		patched, err := catalog.enableModelModes(slug, needFast, needPersistent, builtin)
		if err != nil {
			return err
		}
		if patched {
			catalogChanged = true
			if meta, findErr = catalog.findModel(slug); findErr != nil {
				return findErr
			}
		}
	}
	if reasoningEffort != "" && !meta.hasEffort(reasoningEffort) {
		return newCodexInputError("模型 %s 不支持推理档位 %q", slug, reasoningEffort)
	}
	if codexIsFastTierID(serviceTier) && !meta.supportsFast() {
		return newCodexInputError("模型 %s 未启用 Fast 模式", slug)
	}

	_, configRaw, _, err := readCodexConfig(configPath)
	if err != nil {
		return err
	}
	if revision != filetxn.RevisionSet(configRaw, catalog.raw) {
		return filetxn.ErrConflict
	}
	updatedConfig := configRaw
	model := slug
	if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyModel, &model); err != nil {
		return err
	}
	if len(catalog.entries) > 0 {
		catalogPath := modelsPath
		if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyModelCatalog, &catalogPath); err != nil {
			return err
		}
	} else if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyModelCatalog, nil); err != nil {
		return err
	}
	if reasoningEffort != "" {
		effort := reasoningEffort
		if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyReasoningLevel, &effort); err != nil {
			return err
		}
	} else if clearReasoningEffort {
		if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyReasoningLevel, nil); err != nil {
			return err
		}
	}
	if serviceTier != "" {
		tier := serviceTier
		if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyServiceTier, &tier); err != nil {
			return err
		}
	} else if clearServiceTier {
		if updatedConfig, err = mergeCodexRootKey(updatedConfig, codexRootKeyServiceTier, nil); err != nil {
			return err
		}
	}
	changes := []filetxn.Change{}
	if catalogChanged {
		encoded, err := catalog.encode()
		if err != nil {
			return err
		}
		changes = append(changes, filetxn.Change{Path: modelsPath, Previous: catalog.raw, Next: encoded})
	}
	changes = append(changes, filetxn.Change{Path: configPath, Previous: configRaw, Next: updatedConfig})
	return filetxn.Commit(changes...)
}

// cleanupCodexConfigAfterModelDelete 在删除条目后回退 config.toml：
//   - 目录删空：移除 model_catalog_json（空目录会让 Codex 拒绝启动，回退后使用内置清单）
//   - 被删模型是当前默认模型：移除 model 与 model_reasoning_effort（指向不存在的模型会让 Codex 启动失败）
func cleanupCodexConfigAfterModelDelete(configRaw []byte, slug string, catalogEmpty bool) ([]byte, error) {
	if configRaw == nil {
		return nil, nil
	}
	var config struct {
		Model string `toml:"model"`
	}
	if err := toml.Unmarshal(configRaw, &config); err != nil {
		return nil, err
	}
	var err error
	updated := configRaw
	if catalogEmpty {
		if updated, err = mergeCodexRootKey(updated, codexRootKeyModelCatalog, nil); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(config.Model) == slug {
		if updated, err = mergeCodexRootKey(updated, codexRootKeyModel, nil); err != nil {
			return nil, err
		}
		if updated, err = mergeCodexRootKey(updated, codexRootKeyReasoningLevel, nil); err != nil {
			return nil, err
		}
		if updated, err = mergeCodexRootKey(updated, codexRootKeyServiceTier, nil); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

// mergeCodexRootKey 定点修改 config.toml 根级键（仅限白名单键），保留其余内容与格式。
// value 为 nil 时删除该键；键不存在时插入到首个表头之前（TOML 根级键必须位于任何表头之前）。
func mergeCodexRootKey(raw []byte, key string, value *string) ([]byte, error) {
	if !slices.Contains(codexRootKeys, key) {
		return nil, fmt.Errorf("不支持的 config.toml 根级字段: %s", key)
	}
	return editCodexString(raw, []string{key}, value)
}

// quoteTOMLString 生成 TOML 字符串字面量：优先使用单引号字面量字符串（无需转义），
// 值中含单引号或控制字符时退回到双引号基本字符串并做 TOML 转义。
func quoteTOMLString(value string) string {
	needsEscape := strings.ContainsRune(value, '\'')
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			needsEscape = true
			break
		}
	}
	if !needsEscape {
		return "'" + value + "'"
	}
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '"':
			builder.WriteString(`\"`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				builder.WriteString(fmt.Sprintf(`\u%04X`, r))
			} else {
				builder.WriteRune(r)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}
