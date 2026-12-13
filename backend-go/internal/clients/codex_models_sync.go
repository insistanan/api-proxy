// Codex models.json 内置条目同步与摘要追踪。
package clients

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"

	"insistanan/api-proxy/internal/protocol/codec"
)

// codexBuiltinSyncField 是 models.json 顶层私有字段，记录上次同步时各内置条目的内容摘要。
// Codex 读取模型目录时忽略未知字段，该字段只用于判断条目是否被用户改过。
const codexBuiltinSyncField = "api_proxy_builtin_sync"

type codexBuiltinSyncDoc struct {
	Entries map[string]string `json:"entries"`
}

// syncCodexModelCatalog 只刷新内置条目；目录不存在或为空时不做任何写入
// （此时 Codex 直接使用自带清单，无需快照）。
func syncCodexModelCatalog(modelsPath string, builtin *codexBuiltinCatalog) (codexCatalogWriteResult, bool, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, false, err
	}
	if !catalog.exists || len(catalog.entries) == 0 {
		return codexCatalogWriteResult{}, false, nil
	}
	if !catalog.syncBuiltinEntries(builtin) {
		return codexCatalogWriteResult{}, false, nil
	}
	result, err := catalog.writeResult()
	return result, err == nil, err
}

// resetCodexBuiltinModel 把已定制的内置条目恢复为当前官方版本，之后重新跟随内置清单同步。
func resetCodexBuiltinModel(modelsPath, slug string, builtin *codexBuiltinCatalog) (codexCatalogWriteResult, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, err
	}
	// 先同步建立记录，避免首次同步把其余条目误判为已定制。
	catalog.syncBuiltinEntries(builtin)
	if err := catalog.resetBuiltinModel(slug, builtin); err != nil {
		return codexCatalogWriteResult{}, err
	}
	return catalog.writeResult()
}

func (catalog *codexModelCatalog) resetBuiltinModel(slug string, builtin *codexBuiltinCatalog) error {
	latest, ok := builtin.index[slug]
	if !ok {
		return newCodexInputError("模型 %s 不是 Codex 内置模型", slug)
	}
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return err
		}
		if meta.Slug != slug {
			continue
		}
		catalog.entries[index] = latest
		state, _ := catalog.builtinSyncEntries()
		state[slug] = codexEntryDigest(latest)
		catalog.setBuiltinSyncEntries(state)
		return nil
	}
	return newCodexInputError("模型 %s 不存在", slug)
}

// syncBuiltinEntries 用最新内置清单刷新内置条目并补齐缺失项，返回文件内容是否变化。
// 条目内容与上次同步记录一致（旧数据没有记录时要求与最新条目完全一致）视为未修改，
// 直接替换成最新条目；用户改过的条目保留并清除其同步记录，自定义条目不动。
// model_catalog_json 对 Codex 是整体替换语义：设置后未写入的内置模型将不可见，
// 因此每次写入都保证内置清单完整。
func (catalog *codexModelCatalog) syncBuiltinEntries(builtin *codexBuiltinCatalog) bool {
	if builtin == nil {
		return false
	}
	state, synced := catalog.builtinSyncEntries()
	firstSync := !synced
	next := make(map[string]string, len(builtin.index))
	changed := false
	existing := make(map[string]struct{}, len(catalog.entries))
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		existing[meta.Slug] = struct{}{}
		latest, ok := builtin.index[meta.Slug]
		if !ok {
			continue
		}
		if !codexBuiltinEntryUnmodified(entry, state[meta.Slug], firstSync) {
			continue
		}
		if !bytes.Equal(bytes.TrimSpace(entry), bytes.TrimSpace(latest)) {
			catalog.entries[index] = latest
			changed = true
		}
		next[meta.Slug] = codexEntryDigest(latest)
	}
	for _, entry := range builtin.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		if _, ok := existing[meta.Slug]; ok {
			continue
		}
		catalog.entries = append(catalog.entries, entry)
		next[meta.Slug] = codexEntryDigest(entry)
		changed = true
	}
	if firstSync || !maps.Equal(state, next) {
		catalog.setBuiltinSyncEntries(next)
		changed = true
	}
	return changed
}

// builtinPendingUpdates 统计下次同步会更新或补齐的内置条目数（自定义条目不计）。
func (catalog *codexModelCatalog) builtinPendingUpdates(builtin *codexBuiltinCatalog) int {
	if builtin == nil || !catalog.exists || len(catalog.entries) == 0 {
		return 0
	}
	state, synced := catalog.builtinSyncEntries()
	firstSync := !synced
	count := 0
	seen := make(map[string]struct{}, len(catalog.entries))
	for _, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		seen[meta.Slug] = struct{}{}
		latest, ok := builtin.index[meta.Slug]
		if !ok {
			continue
		}
		if !codexBuiltinEntryUnmodified(entry, state[meta.Slug], firstSync) {
			continue
		}
		if !bytes.Equal(bytes.TrimSpace(entry), bytes.TrimSpace(latest)) {
			count++
		}
	}
	for _, entry := range builtin.entries {
		if meta, err := codexCatalogEntryMeta(entry); err == nil {
			if _, ok := seen[meta.Slug]; !ok {
				count++
			}
		}
	}
	return count
}

// codexBuiltinEntryUnmodified 判断内置条目是否仍未被用户修改：
// 首次同步（没有同步记录）时视为未修改，把旧数据一次性对齐到当前内置清单；
// 之后比较内容摘要，摘要不一致说明用户改过，保留原条目。
func codexBuiltinEntryUnmodified(entry json.RawMessage, recordedDigest string, firstSync bool) bool {
	if firstSync {
		return true
	}
	digest := codexEntryDigest(entry)
	if digest == "" {
		return false
	}
	return recordedDigest == digest
}

// codexEntryDigest 对条目做稳定摘要：解析后重新序列化（键排序、去空白），
// 避免仅因格式差异判定为用户修改。
func codexEntryDigest(raw json.RawMessage) string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return ""
	}
	sum := sha256.Sum256(codec.MustMarshal(value))
	return hex.EncodeToString(sum[:])
}

// builtinSyncEntries 返回同步记录；第二返回值表示是否同步过。
// 同步过但记录为空（内置条目全部被定制）与从未同步要区分开，否则下次同步会覆盖定制内容。
func (catalog *codexModelCatalog) builtinSyncEntries() (map[string]string, bool) {
	raw, ok := catalog.doc[codexBuiltinSyncField]
	if !ok {
		return map[string]string{}, false
	}
	var doc codexBuiltinSyncDoc
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Entries == nil {
		return map[string]string{}, false
	}
	return doc.Entries, true
}

func (catalog *codexModelCatalog) setBuiltinSyncEntries(entries map[string]string) {
	if catalog.doc == nil {
		catalog.doc = map[string]json.RawMessage{}
	}
	if entries == nil {
		entries = map[string]string{}
	}
	catalog.doc[codexBuiltinSyncField] = codec.MustMarshal(codexBuiltinSyncDoc{Entries: entries})
}
