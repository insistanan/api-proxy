package clients

import (
	"slices"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

// mergeOpenCodeProviders 以文件现有条目为底合并编辑器字段；source 与 fields 代际不同时先迁移旧条目，
// 否则留空的密钥会因读不到旧值而被清除。
func mergeOpenCodeProviders(existing map[string]interface{}, providers []SaveOpenCodeProvider, source, fields openCodeFields) map[string]interface{} {
	result := make(map[string]interface{}, len(providers))
	mergeModel := mergeOpenCodeModel
	if fields.v2 {
		mergeModel = mergeOpenCodeV2Model
	}
	for _, provider := range providers {
		old := objectValue(existing[provider.ID])
		if source != fields {
			migrateOpenCodeProvider(old, source, fields)
		}
		old[fields.sdk] = fields.packageForProtocol(provider.Protocol, provider.NPM)
		setOptionalString(old, "name", provider.Name)

		options := objectValue(old[fields.options])
		for key := range options {
			if key != "baseURL" && key != "apiKey" && (fields.v2 || key != "headers") {
				delete(options, key)
			}
		}
		for key, value := range provider.Options {
			options[key] = value
		}
		setOptionalString(options, "baseURL", provider.BaseURL)
		switch provider.APIKeyAction {
		case "replace":
			setOptionalString(options, "apiKey", provider.APIKey)
		case "remove":
			delete(options, "apiKey")
		}
		setOptionalObject(fields.headers(old, options), "headers", provider.Headers)
		setOptionalObject(old, fields.options, options)

		oldModels := objectValue(old["models"])
		models := make(map[string]interface{}, len(provider.Models))
		for _, model := range provider.Models {
			models[model.Key] = mergeModel(objectValue(oldModels[model.Key]), model)
		}
		setOptionalObject(old, "models", models)
		result[provider.ID] = old
	}
	return result
}

// migrateOpenCodeProvider 把提供商条目就地改为目标代际的字段位置，保留密钥、地址与扩展选项；
// 请求头随后由编辑器整体回写，这里只清掉旧位置。
func migrateOpenCodeProvider(provider map[string]interface{}, from, to openCodeFields) {
	options := objectValue(provider[from.options])
	delete(from.headers(provider, options), "headers")
	delete(provider, from.sdk)
	delete(provider, from.options)
	setOptionalObject(provider, to.options, options)
}

// mergeOpenCodeModel 只替换编辑器拥有的字段，保留模型及思考变体中的扩展字段；
// 遇到 V2 的 modelID/settings/capabilities/variants 数组时就地迁回 V1 结构。
func mergeOpenCodeModel(existing map[string]interface{}, model SaveOpenCodeModel) map[string]interface{} {
	_, v2Variants := existing["variants"].([]interface{})
	oldVariants := openCodeVariantEntries(existing["variants"])
	variants := make(map[string]interface{}, len(model.Variants))

	// 编辑器已从 V2 字段读出模型 ID、选项与识图开关，并随本次请求整体回写。
	for _, key := range []string{"modelID", "settings", "capabilities"} {
		delete(existing, key)
	}
	applyOpenCodeImageDefaults(existing)
	setOptionalString(existing, "id", model.APIModelID)
	setOptionalString(existing, "name", model.Name)
	for name, variant := range model.Variants {
		value := copyObject(oldVariants[name])
		if v2Variants {
			value = flattenOpenCodeV2Variant(value)
		}
		setOptionalString(value, "reasoningEffort", variant.ReasoningEffort)
		setOptionalObject(variants, name, value)
	}
	setOpenCodeModelLimits(existing, model)
	options := copyObject(model.Options)
	delete(options, "reasoningEffort")
	setOptionalString(options, "reasoningEffort", model.DefaultReasoningEffort)
	setOptionalObject(existing, "options", options)
	setOptionalObject(existing, "variants", variants)
	return existing
}

// flattenOpenCodeV2Variant 把 V2 数组项 {id, settings} 展平为 V1 变体对象，保留扩展字段。
func flattenOpenCodeV2Variant(entry map[string]interface{}) map[string]interface{} {
	settings := objectValue(entry["settings"])
	delete(entry, "id")
	delete(entry, "settings")
	for key, value := range settings {
		entry[key] = value
	}
	return entry
}

// mergeOpenCodeV2Model 写入 V2 原生模型字段，并把 V1 的 options/id/variants
// 结构就地迁移为本代字段，避免同一模型混用两代嵌套格式。
func mergeOpenCodeV2Model(existing map[string]interface{}, model SaveOpenCodeModel) map[string]interface{} {
	// 旧版编辑器不发送该字段，只有显式选择跟随时才移除模型级覆盖。
	if model.ThinkingSignature != "" {
		compat := copyObject(objectValue(existing["compatibility"]))
		if model.ThinkingSignature == "inherit" {
			delete(compat, "requireSignature")
		} else {
			compat["requireSignature"] = model.ThinkingSignature == "require"
		}
		setOptionalObject(existing, "compatibility", compat)
	}
	settings := copyObject(openCodeModelSettings(existing, openCodeFormatV2))
	inputs, outputs := openCodeCapabilityValues(model.Options)
	for _, key := range []string{"attachment", "modalities", "reasoningEffort"} {
		delete(settings, key)
	}
	for key, value := range model.Options {
		if key != "attachment" && key != "modalities" && key != "reasoningEffort" {
			settings[key] = value
		}
	}
	// V2 用模型级 settings.reasoningEffort 表示默认思考等级，变体仍按需覆盖。
	setOptionalString(settings, "reasoningEffort", model.DefaultReasoningEffort)

	apiModelID := strings.TrimSpace(model.APIModelID)
	if apiModelID == "" {
		apiModelID = codec.StringValue(existing["modelID"])
	}
	setOptionalString(existing, "modelID", apiModelID)
	setOptionalString(existing, "name", model.Name)
	delete(existing, "id")
	delete(existing, "options")

	capabilities := copyObject(objectValue(existing["capabilities"]))
	capabilities["input"] = inputs
	if len(outputs) > 0 {
		capabilities["output"] = outputs
	} else if _, configured := capabilities["output"]; !configured {
		capabilities["output"] = []string{"text"}
	}
	existing["capabilities"] = capabilities

	variants := mergeOpenCodeV2Variants(existing["variants"], model.Variants)
	if len(variants) > 0 {
		existing["variants"] = variants
	} else {
		delete(existing, "variants")
	}
	setOptionalObject(existing, "settings", settings)
	setOpenCodeModelLimits(existing, model)
	return existing
}

func setOpenCodeModelLimits(existing map[string]interface{}, model SaveOpenCodeModel) {
	limits := copyObject(objectValue(existing["limit"]))
	for key, value := range map[string]int{
		"context": model.ContextLimit,
		"input":   model.InputLimit,
		"output":  model.OutputLimit,
	} {
		delete(limits, key)
		if value > 0 {
			limits[key] = value
		}
	}
	setOptionalObject(existing, "limit", limits)
}

// openCodeCapabilityValues 读取编辑器提交的识图开关（仍沿用 V1 字段名），
// 转换为 V2 capabilities.input/output；输入未配置时默认启用图片输入。
func openCodeCapabilityValues(options map[string]interface{}) ([]string, []string) {
	modalities := objectValue(options["modalities"])
	inputs := stringListValue(modalities["input"])
	outputs := stringListValue(modalities["output"])
	if len(inputs) == 0 {
		if attachment, exists := options["attachment"]; exists && attachment == false {
			inputs = []string{"text"}
		} else {
			inputs = []string{"text", "image"}
		}
	}
	return inputs, outputs
}

func mergeOpenCodeV2Variants(raw interface{}, variants map[string]SaveOpenCodeVariant) []interface{} {
	existing := openCodeVariantEntries(raw)
	names := make([]string, 0, len(variants))
	for name := range variants {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]interface{}, 0, len(names))
	for _, name := range names {
		entry := copyObject(existing[name])
		entry["id"] = name
		settings := objectValue(entry["settings"])
		setOptionalString(settings, "reasoningEffort", variants[name].ReasoningEffort)
		setOptionalObject(entry, "settings", settings)
		delete(entry, "reasoningEffort")
		result = append(result, entry)
	}
	return result
}

// applyOpenCodeImageDefaults declares image attachment support without replacing configured capabilities.
func applyOpenCodeImageDefaults(model map[string]interface{}) {
	if _, configured := model["attachment"]; !configured {
		model["attachment"] = true
	}
	if _, configured := model["modalities"]; !configured {
		model["modalities"] = map[string]interface{}{
			"input":  []string{"text", "image"},
			"output": []string{"text"},
		}
	}
}

func openCodeProviderViews(root map[string]interface{}, format string) []OpenCodeProviderView {
	fields := openCodeProviderFields(format)
	providers := objectValue(root[fields.providers])
	result := make([]OpenCodeProviderView, 0, len(providers))
	for id, rawProvider := range providers {
		provider := objectValue(rawProvider)
		options := objectValue(provider[fields.options])
		apiKey := codec.StringValue(options["apiKey"])
		sdk := codec.StringValue(provider[fields.sdk])
		viewOptions := copyObject(options)
		delete(viewOptions, "apiKey")
		delete(viewOptions, "baseURL")
		if !fields.v2 {
			delete(viewOptions, "headers")
		}
		protocol := fields.protocolForPackage(sdk)
		models := openCodeModelViews(objectValue(provider["models"]), format)
		if !fields.v2 || protocol != "messages" {
			for i := range models {
				models[i].ThinkingSignature = ""
			}
		}
		result = append(result, OpenCodeProviderView{
			ID: id, Name: codec.StringValue(provider["name"]), Protocol: protocol, NPM: sdk,
			Headers: stringMapValue(fields.headers(provider, options)["headers"]),
			BaseURL: codec.StringValue(options["baseURL"]), APIKeyMasked: maskOpenCodeSecret(apiKey),
			APIKeyPresent: apiKey != "", Options: viewOptions,
			Models: models,
		})
	}
	return result
}

func openCodeModelViews(models map[string]interface{}, format string) []OpenCodeModelView {
	result := make([]OpenCodeModelView, 0, len(models))
	for key, rawModel := range models {
		model := objectValue(rawModel)
		limits := objectValue(model["limit"])
		options := openCodeModelSettings(model, format)
		apiModelID := codec.StringValue(model["id"])
		if format == openCodeFormatV2 {
			if id := codec.StringValue(model["modelID"]); id != "" {
				apiModelID = id
			}
		}
		reasoningEffort := codec.StringValue(options["reasoningEffort"])
		if format == openCodeFormatV2 && reasoningEffort == "" {
			reasoningEffort = codec.StringValue(objectValue(model["options"])["reasoningEffort"])
		}
		viewOptions := copyObject(options)
		delete(viewOptions, "reasoningEffort")
		if format == openCodeFormatV2 {
			viewOptions = openCodeV2ModelOptions(model, viewOptions)
		}
		signature := "inherit"
		if required, ok := objectValue(model["compatibility"])["requireSignature"].(bool); ok {
			signature = "allow"
			if required {
				signature = "require"
			}
		}
		viewVariants := openCodeVariantViewsForFormat(model["variants"], format == openCodeFormatV2)
		result = append(result, OpenCodeModelView{
			Key: key, APIModelID: apiModelID, Name: codec.StringValue(model["name"]),
			ContextLimit: intValue(limits["context"]), InputLimit: intValue(limits["input"]), OutputLimit: intValue(limits["output"]),
			DefaultReasoningEffort: reasoningEffort, ThinkingSignature: signature, Options: viewOptions, Variants: viewVariants,
		})
	}
	return result
}

func openCodeVariantViewsForFormat(raw interface{}, v2 bool) map[string]OpenCodeVariantView {
	if !v2 {
		raw = objectValue(raw)
	}
	result := map[string]OpenCodeVariantView{}
	_, array := raw.([]interface{})
	for name, variant := range openCodeVariantEntries(raw) {
		if v2 && array {
			variant = objectValue(variant["settings"])
		}
		result[name] = OpenCodeVariantView{ReasoningEffort: codec.StringValue(variant["reasoningEffort"])}
	}
	return result
}

// openCodeVariantEntries 保留扩展字段，供两代配置的变体读写共用。
func openCodeVariantEntries(raw interface{}) map[string]map[string]interface{} {
	result := map[string]map[string]interface{}{}
	switch variants := raw.(type) {
	case []interface{}:
		for _, item := range variants {
			entry := objectValue(item)
			if id := codec.StringValue(entry["id"]); id != "" {
				result[id] = entry
			}
		}
	case map[string]interface{}:
		for name, item := range variants {
			result[name] = objectValue(item)
		}
	}
	return result
}

func openCodeModelSettings(model map[string]interface{}, format string) map[string]interface{} {
	settings := objectValue(model[openCodeProviderFields(format).options])
	if format == openCodeFormatV2 && len(settings) == 0 {
		return objectValue(model["options"])
	}
	return settings
}

// openCodeV2ModelOptions 仅投影识图能力；选项与默认思考等级由调用方统一读取。
func openCodeV2ModelOptions(model, options map[string]interface{}) map[string]interface{} {
	capabilities := objectValue(model["capabilities"])
	inputs := stringListValue(capabilities["input"])
	outputs := stringListValue(capabilities["output"])
	if len(inputs) == 0 && len(outputs) == 0 {
		return options
	}
	options["modalities"] = map[string]interface{}{"input": inputs, "output": outputs}
	options["attachment"] = slices.Contains(inputs, "image")
	return options
}

func stringListValue(value interface{}) []string {
	items, ok := value.([]interface{})
	if !ok {
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func maskOpenCodeSecret(secret string) string {
	if secret == "" {
		return ""
	}
	if strings.HasPrefix(secret, "{env:") && strings.HasSuffix(secret, "}") {
		return secret
	}
	if len(secret) <= 8 {
		return "已配置"
	}
	return secret[:4] + "..." + secret[len(secret)-4:]
}
