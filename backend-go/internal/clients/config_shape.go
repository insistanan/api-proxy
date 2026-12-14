package clients

import (
	"fmt"
	"math"
)

func configObjectField(root map[string]interface{}, key, path string) (map[string]interface{}, error) {
	value, exists := root[key]
	if !exists {
		return map[string]interface{}{}, nil
	}
	object, ok := value.(map[string]interface{})
	if !ok || object == nil {
		return nil, fmt.Errorf("%s 必须是对象", path)
	}
	return object, nil
}

func configStringFields(object map[string]interface{}, path string, fields ...string) error {
	for _, field := range fields {
		if value, exists := object[field]; exists {
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%s.%s 必须是字符串", path, field)
			}
		}
	}
	return nil
}

func validateOpenCodeShape(root map[string]interface{}) error {
	if root == nil {
		return fmt.Errorf("OpenCode 根节点必须是对象")
	}
	if err := configStringFields(root, "配置", "small_model"); err != nil {
		return err
	}
	// V2 的根级 model 允许字符串或 {providerID, model, variant} 对象。
	if value, exists := root["model"]; exists {
		switch value.(type) {
		case string, map[string]interface{}:
		default:
			return fmt.Errorf("配置.model 必须是字符串或对象")
		}
	}
	for _, format := range []string{openCodeFormatV1, openCodeFormatV2} {
		if err := validateOpenCodeProviders(root, openCodeProviderFields(format)); err != nil {
			return err
		}
	}
	return nil
}

// configObjectValues 统一对象集合的路径与类型检查，字段规则仍由格式本身决定。
func configObjectValues(root map[string]interface{}, key, path string, visit func(map[string]interface{}, string) error) error {
	objects, err := configObjectField(root, key, path)
	if err != nil {
		return err
	}
	return configVisitObjects(objects, path, visit)
}

func configVisitObjects(objects map[string]interface{}, path string, visit func(map[string]interface{}, string) error) error {
	for name := range objects {
		itemPath := path + "." + name
		item, err := configObjectField(objects, name, itemPath)
		if err != nil {
			return err
		}
		if err := visit(item, itemPath); err != nil {
			return err
		}
	}
	return nil
}

func configArrayObjects(value interface{}, path string, visit func(map[string]interface{}, string) error) error {
	items, ok := value.([]interface{})
	if !ok {
		return fmt.Errorf("%s 必须是数组", path)
	}
	for index, value := range items {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		item, ok := value.(map[string]interface{})
		if !ok {
			return fmt.Errorf("%s 必须是对象", itemPath)
		}
		if err := visit(item, itemPath); err != nil {
			return err
		}
	}
	return nil
}

func validateOpenCodeProviders(root map[string]interface{}, fields openCodeFields) error {
	return configObjectValues(root, fields.providers, fields.providers, func(provider map[string]interface{}, path string) error {
		if err := configStringFields(provider, path, "name", fields.sdk); err != nil {
			return err
		}
		optionsPath := path + "." + fields.options
		options, err := configObjectField(provider, fields.options, optionsPath)
		if err != nil {
			return err
		}
		if err := configStringFields(options, optionsPath, "baseURL", "apiKey"); err != nil {
			return err
		}
		headersPath := optionsPath + ".headers"
		if fields.v2 {
			headersPath = path + ".headers"
		}
		headers, err := configObjectField(fields.headers(provider, options), "headers", headersPath)
		if err != nil {
			return err
		}
		for key := range headers {
			if err := configStringFields(headers, headersPath, key); err != nil {
				return err
			}
		}
		return configObjectValues(provider, "models", path+".models", func(model map[string]interface{}, path string) error {
			return validateOpenCodeModelShape(model, path, fields)
		})
	})
}

func validateOpenCodeModelShape(model map[string]interface{}, path string, fields openCodeFields) error {
	stringsToCheck := []string{"id", "name"}
	if fields.v2 {
		stringsToCheck = append([]string{"modelID"}, stringsToCheck...)
	}
	if err := configStringFields(model, path, stringsToCheck...); err != nil {
		return err
	}
	if _, err := configObjectField(model, fields.options, path+"."+fields.options); err != nil {
		return err
	}
	if err := validateOpenCodeModelLimits(model, path); err != nil {
		return err
	}
	if fields.v2 {
		compat, err := configObjectField(model, "compatibility", path+".compatibility")
		if err != nil {
			return err
		}
		if value, exists := compat["requireSignature"]; exists {
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s.compatibility.requireSignature 必须是布尔值", path)
			}
		}
		if err := validateOpenCodeCapabilities(model, path); err != nil {
			return err
		}
		if variants, ok := model["variants"].([]interface{}); ok {
			return configArrayObjects(variants, path+".variants", func(variant map[string]interface{}, path string) error {
				if err := configStringFields(variant, path, "id"); err != nil {
					return err
				}
				_, err := configObjectField(variant, "settings", path+".settings")
				return err
			})
		}
		if value, exists := model["variants"]; exists {
			variants, ok := value.(map[string]interface{})
			if !ok {
				return fmt.Errorf("%s.variants 必须是数组或对象", path)
			}
			return configVisitObjects(variants, path+".variants", validateOpenCodeVariantShape)
		}
	}
	return configObjectValues(model, "variants", path+".variants", validateOpenCodeVariantShape)
}

func validateOpenCodeVariantShape(variant map[string]interface{}, path string) error {
	return configStringFields(variant, path, "reasoningEffort")
}

func validateOpenCodeModelLimits(model map[string]interface{}, path string) error {
	limits, err := configObjectField(model, "limit", path+".limit")
	if err != nil {
		return err
	}
	for _, field := range []string{"context", "input", "output"} {
		value, exists := limits[field]
		if !exists {
			continue
		}
		number, ok := value.(float64)
		if !ok || number < 0 || math.Trunc(number) != number {
			return fmt.Errorf("%s.limit.%s 必须是非负整数", path, field)
		}
	}
	return nil
}

func validateOpenCodeCapabilities(model map[string]interface{}, path string) error {
	capabilities, err := configObjectField(model, "capabilities", path+".capabilities")
	if err != nil {
		return err
	}
	if value, exists := capabilities["tools"]; exists {
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s.capabilities.tools 必须是布尔值", path)
		}
	}
	for _, field := range []string{"input", "output"} {
		if err := validateStringArray(capabilities[field], path+".capabilities."+field); err != nil {
			return err
		}
	}
	return nil
}

func validateStringArray(value interface{}, path string) error {
	if value == nil {
		return nil
	}
	items, ok := value.([]interface{})
	if !ok {
		return fmt.Errorf("%s 必须是字符串数组", path)
	}
	return configStringArrayItems(items, path)
}

func configStringArrayItems(items []interface{}, path string) error {
	for _, item := range items {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("%s 必须是字符串数组", path)
		}
	}
	return nil
}

func validateDSHShape(root map[string]interface{}) error {
	piAI, err := configObjectField(root, "llm-pi-ai", "llm-pi-ai")
	if err != nil {
		return err
	}
	providers, err := configObjectField(piAI, "providers", "llm-pi-ai.providers")
	if err != nil {
		return err
	}
	if err := configVisitObjects(providers, "providers", func(provider map[string]interface{}, path string) error {
		if err := configStringFields(provider, path, "apiKeyEnv", "api", "baseURL", "displayName"); err != nil {
			return err
		}
		if value, exists := provider["models"]; exists {
			return configArrayObjects(value, path+".models", validateDSHModelShape)
		}
		return nil
	}); err != nil {
		return err
	}
	for key, fields := range map[string][]string{"agent-default-model": {"provider", "model"}, "ui-theme": {"preference"}} {
		object, err := configObjectField(root, key, key)
		if err != nil {
			return err
		}
		if err := configStringFields(object, key, fields...); err != nil {
			return err
		}
	}
	return nil
}

func validateDSHModelShape(model map[string]interface{}, path string) error {
	if err := configStringFields(model, path, "id", "name"); err != nil {
		return err
	}
	for _, field := range []string{"contextWindow", "maxTokens"} {
		value, exists := model[field]
		if !exists {
			continue
		}
		number, ok := value.(int)
		if !ok || number <= 0 {
			return fmt.Errorf("%s.%s 必须是正整数", path, field)
		}
	}
	value, exists := model["input"]
	if !exists {
		return nil
	}
	items, ok := value.([]interface{})
	if !ok {
		return fmt.Errorf("%s.input 必须是字符串数组", path)
	}
	return configStringArrayItems(items, path+".input")
}
