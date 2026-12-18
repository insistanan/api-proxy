package clients

import (
	"fmt"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func saveOpenCodeConfiguration(req SaveOpenCodeConfigRequest) (string, string, error) {
	if req.Revision == nil {
		return "", "", filetxn.ErrRevisionRequired
	}
	openCodeConfigMu.Lock()
	defer openCodeConfigMu.Unlock()

	path, err := agentpaths.OpenCodeConfig()
	if err != nil {
		return "", "", err
	}
	root, raw, err := readOpenCodeConfig(path)
	if err != nil {
		return path, "", fmt.Errorf("读取 OpenCode 配置失败: %w", err)
	}
	if *req.Revision != sha256HexOrEmpty(raw) {
		return path, "", filetxn.ErrConflict
	}
	if _, exists := root["$schema"]; !exists {
		root["$schema"] = openCodeSchemaURL
	}
	// 写入格式跟随已安装的 OpenCode 主版本；跨代保存时迁移并移除旧字段。
	fileFormat := openCodeConfigFormat(root)
	source := openCodeProviderFields(fileFormat)
	fields := openCodeProviderFields(openCodeTargetFormat(fileFormat))
	if !fields.v2 {
		for _, provider := range req.Providers {
			for _, model := range provider.Models {
				if model.ThinkingSignature != "" {
					return path, "", invalidClientInput(fmt.Errorf("历史思考签名需要 OpenCode V2，请刷新配置"))
				}
			}
		}
	}
	root[fields.providers] = mergeOpenCodeProviders(objectValue(root[source.providers]), req.Providers, source, fields)
	for _, field := range []string{"provider", "providers"} {
		if field != fields.providers {
			delete(root, field)
		}
	}
	data, err := writeClientJSON(path, "OpenCode", raw, root)
	if err != nil {
		return path, "", err
	}
	return path, sha256HexOrEmpty(data), nil
}
