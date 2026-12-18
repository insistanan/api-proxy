package config

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// DefaultOfficialImageModel 是内置图片生成技能的默认模型。
const DefaultOfficialImageModel = "gpt-image-2"

var officialImageSizePattern = regexp.MustCompile(`^(?i)(auto|[124]K|[1-9]\d*[xX×][1-9]\d*)$`)

// OfficialSkillsSettings 保存所有内置官方技能的业务设置（持久化在 .config/settings/official-skills.json）。
// 网关地址、代理访问密钥及宿主机本地路径/代理留在 ~/.api-proxy/official/connection.json。
type OfficialSkillsSettings struct {
	GenerateImage GenerateImageSkillSettings `json:"generateImage"`
	WebResearch   WebResearchSkillSettings   `json:"webResearch"`
}

// GenerateImageSkillSettings 保存图片生成官方技能的默认生成参数。
type GenerateImageSkillSettings struct {
	Model   string `json:"model"`
	Size    string `json:"size"`
	Quality string `json:"quality"`
	Format  string `json:"format"`
	Count   int    `json:"count"`
}

// WebResearchSkillSettings 保存联网研究官方技能的默认模式、渠道与预算。
type WebResearchSkillSettings struct {
	Mode        string   `json:"mode"`
	Language    string   `json:"language"`
	SearchID    string   `json:"searchId"`
	ReadID      string   `json:"readId"`
	Channels    []string `json:"channels"`
	Limit       int      `json:"limit"`
	Searches    int      `json:"searches"`
	Reads       int      `json:"reads"`
	Seconds     int      `json:"seconds"`
	SaveSources bool     `json:"saveSources"`
}

// DefaultGenerateImageSkillSettings 返回图片生成技能默认值。
func DefaultGenerateImageSkillSettings() GenerateImageSkillSettings {
	return GenerateImageSkillSettings{
		Model: DefaultOfficialImageModel,
		Count: 1,
	}
}

// DefaultWebResearchSkillSettings 返回联网研究技能默认值。
func DefaultWebResearchSkillSettings() WebResearchSkillSettings {
	return WebResearchSkillSettings{
		Mode:        "standard",
		Channels:    []string{},
		Limit:       5,
		Searches:    8,
		Reads:       8,
		Seconds:     180,
		SaveSources: false,
	}
}

// DefaultOfficialSkillsSettings 返回内置官方技能的默认业务配置。
func DefaultOfficialSkillsSettings() OfficialSkillsSettings {
	return OfficialSkillsSettings{
		GenerateImage: DefaultGenerateImageSkillSettings(),
		WebResearch:   DefaultWebResearchSkillSettings(),
	}
}

// NormalizeGenerateImageSkillSettings 规整空白与大小写，保留无效值给校验器处理。
func NormalizeGenerateImageSkillSettings(settings GenerateImageSkillSettings) GenerateImageSkillSettings {
	settings.Model = strings.TrimSpace(settings.Model)
	settings.Size = strings.TrimSpace(settings.Size)
	settings.Quality = strings.ToLower(strings.TrimSpace(settings.Quality))
	settings.Format = strings.ToLower(strings.TrimSpace(settings.Format))
	return settings
}

// NormalizeWebResearchSkillSettings 规整联网研究设置的空白并去重允许渠道列表。
func NormalizeWebResearchSkillSettings(settings WebResearchSkillSettings) WebResearchSkillSettings {
	settings.Mode = strings.TrimSpace(settings.Mode)
	settings.Language = strings.TrimSpace(settings.Language)
	settings.SearchID = strings.TrimSpace(settings.SearchID)
	settings.ReadID = strings.TrimSpace(settings.ReadID)
	channels := make([]string, 0, len(settings.Channels))
	for _, ch := range settings.Channels {
		ch = strings.TrimSpace(ch)
		if ch != "" && !slices.Contains(channels, ch) {
			channels = append(channels, ch)
		}
	}
	settings.Channels = channels
	return settings
}

// NormalizeOfficialSkillsSettings 统一规范化官方技能业务设置。
func NormalizeOfficialSkillsSettings(settings OfficialSkillsSettings) OfficialSkillsSettings {
	settings.GenerateImage = NormalizeGenerateImageSkillSettings(settings.GenerateImage)
	settings.WebResearch = NormalizeWebResearchSkillSettings(settings.WebResearch)
	return settings
}

// UnmarshalJSON 拒绝未知字段与 null 子对象。
func (settings *OfficialSkillsSettings) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("官方技能设置必须是 JSON 对象")
	}
	for _, name := range []string{"generateImage", "webResearch"} {
		if raw, exists := fields[name]; exists && isNullJSON(raw) {
			return fmt.Errorf("%s 设置不能为 null", name)
		}
	}
	type plain OfficialSkillsSettings
	return decodeStrictConfigJSON(data, (*plain)(settings))
}

// ValidateGenerateImageSkillSettings 校验图片生成官方技能的业务参数。
func ValidateGenerateImageSkillSettings(settings GenerateImageSkillSettings) error {
	if strings.TrimSpace(settings.Model) == "" {
		return fmt.Errorf("请选择或填写默认图片模型")
	}
	if len(settings.Model) > 256 || strings.ContainsAny(settings.Model, "\r\n\x00") {
		return fmt.Errorf("默认图片模型不能超过 256 字节或包含控制字符")
	}
	if settings.Size != "" && !officialImageSizePattern.MatchString(settings.Size) {
		return fmt.Errorf("图片尺寸格式无效: %q", settings.Size)
	}
	switch settings.Quality {
	case "", "auto", "low", "medium", "high":
	default:
		return fmt.Errorf("不支持的图片质量: %q", settings.Quality)
	}
	switch settings.Format {
	case "", "png", "jpeg", "webp", "gif", "svg":
	default:
		return fmt.Errorf("不支持的输出格式: %q", settings.Format)
	}
	if settings.Count < 1 || settings.Count > 10 {
		return fmt.Errorf("图片数量须为 1 至 10")
	}
	if settings.Format == "svg" && settings.Count != 1 {
		return fmt.Errorf("SVG 仅支持单张输出")
	}
	return nil
}

// ValidateWebResearchSkillSettings 校验联网研究官方技能的模式、渠道和预算。
func ValidateWebResearchSkillSettings(settings WebResearchSkillSettings) error {
	if !slices.Contains([]string{"quick", "standard", "deep", "explore"}, settings.Mode) {
		return fmt.Errorf("不支持的研究模式: %q", settings.Mode)
	}
	if settings.Limit < 1 || settings.Searches < 1 || settings.Reads < 1 || settings.Seconds < 1 {
		return fmt.Errorf("请检查研究结果数与调用预算，须为正整数")
	}
	if len(settings.Language) > 64 || strings.ContainsAny(settings.Language, "\r\n\x00") {
		return fmt.Errorf("搜索语言设置无效")
	}
	for _, ch := range []string{settings.SearchID, settings.ReadID} {
		if ch != "" && len(settings.Channels) > 0 && !slices.Contains(settings.Channels, ch) {
			return fmt.Errorf("首选渠道必须在允许范围内")
		}
	}
	return nil
}

// ValidateOfficialSkillsSettings 校验全部内置官方技能的业务配置。
func ValidateOfficialSkillsSettings(settings OfficialSkillsSettings) error {
	if err := ValidateGenerateImageSkillSettings(settings.GenerateImage); err != nil {
		return fmt.Errorf("图片生成设置无效: %w", err)
	}
	if err := ValidateWebResearchSkillSettings(settings.WebResearch); err != nil {
		return fmt.Errorf("联网研究设置无效: %w", err)
	}
	return nil
}

// applyOfficialSkillsDefaults 为缺失字段补默认值；显式写入的 0 或空串保留给校验器。
func applyOfficialSkillsDefaults(settings *OfficialSkillsSettings, raw json.RawMessage) (bool, error) {
	previous := cloneOfficialSkillsSettings(*settings)
	next := DefaultOfficialSkillsSettings()
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &next); err != nil {
			return false, fmt.Errorf("解析官方技能配置失败: %w", err)
		}
	}
	*settings = NormalizeOfficialSkillsSettings(next)
	changed := len(raw) == 0 || !officialSkillsSettingsEqual(*settings, previous)
	return changed, nil
}

func officialSkillsSettingsEqual(a, b OfficialSkillsSettings) bool {
	return a.GenerateImage == b.GenerateImage &&
		a.WebResearch.Mode == b.WebResearch.Mode &&
		a.WebResearch.Language == b.WebResearch.Language &&
		a.WebResearch.SearchID == b.WebResearch.SearchID &&
		a.WebResearch.ReadID == b.WebResearch.ReadID &&
		a.WebResearch.Limit == b.WebResearch.Limit &&
		a.WebResearch.Searches == b.WebResearch.Searches &&
		a.WebResearch.Reads == b.WebResearch.Reads &&
		a.WebResearch.Seconds == b.WebResearch.Seconds &&
		a.WebResearch.SaveSources == b.WebResearch.SaveSources &&
		slices.Equal(a.WebResearch.Channels, b.WebResearch.Channels)
}

func isZeroOfficialSkillsSettings(settings OfficialSkillsSettings) bool {
	return settings.GenerateImage == (GenerateImageSkillSettings{}) &&
		settings.WebResearch.Mode == "" &&
		settings.WebResearch.Language == "" &&
		settings.WebResearch.SearchID == "" &&
		settings.WebResearch.ReadID == "" &&
		len(settings.WebResearch.Channels) == 0 &&
		settings.WebResearch.Limit == 0 &&
		settings.WebResearch.Searches == 0 &&
		settings.WebResearch.Reads == 0 &&
		settings.WebResearch.Seconds == 0 &&
		!settings.WebResearch.SaveSources
}

func cloneOfficialSkillsSettings(settings OfficialSkillsSettings) OfficialSkillsSettings {
	settings.WebResearch.Channels = slices.Clone(settings.WebResearch.Channels)
	if settings.WebResearch.Channels == nil {
		settings.WebResearch.Channels = []string{}
	}
	return settings
}

// GetOfficialSkillsSettings 返回官方技能业务设置的深拷贝快照。
func (cm *ConfigManager) GetOfficialSkillsSettings() OfficialSkillsSettings {
	snapshot := cm.readSnapshot()
	return cloneOfficialSkillsSettings(snapshot.config.OfficialSkills)
}

// UpdateOfficialSkillsSettings 原子替换全部官方技能业务设置。
func (cm *ConfigManager) UpdateOfficialSkillsSettings(settings OfficialSkillsSettings) error {
	settings = NormalizeOfficialSkillsSettings(settings)
	if err := ValidateOfficialSkillsSettings(settings); err != nil {
		return proxyConfigErrorf("官方技能配置无效: %v", err)
	}
	return cm.mutateConfig(func(candidate *Config) error {
		candidate.OfficialSkills = cloneOfficialSkillsSettings(settings)
		return nil
	})
}

// UpdateGenerateImageSkillSettings 原子更新图片生成技能的业务设置。
func (cm *ConfigManager) UpdateGenerateImageSkillSettings(settings GenerateImageSkillSettings) error {
	settings = NormalizeGenerateImageSkillSettings(settings)
	if err := ValidateGenerateImageSkillSettings(settings); err != nil {
		return proxyConfigErrorf("图片生成配置无效: %v", err)
	}
	return cm.mutateConfig(func(candidate *Config) error {
		candidate.OfficialSkills.GenerateImage = settings
		return nil
	})
}

// UpdateWebResearchSkillSettings 原子更新联网研究技能的业务设置。
func (cm *ConfigManager) UpdateWebResearchSkillSettings(settings WebResearchSkillSettings) error {
	settings = NormalizeWebResearchSkillSettings(settings)
	if err := ValidateWebResearchSkillSettings(settings); err != nil {
		return proxyConfigErrorf("联网研究配置无效: %v", err)
	}
	return cm.mutateConfig(func(candidate *Config) error {
		candidate.OfficialSkills.WebResearch = cloneOfficialSkillsSettings(OfficialSkillsSettings{WebResearch: settings}).WebResearch
		return nil
	})
}
