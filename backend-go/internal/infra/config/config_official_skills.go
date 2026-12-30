package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// DefaultOfficialImageModel 是内置图片生成技能的默认模型。
const DefaultOfficialImageModel = "gpt-image-2"

var officialImageSizePattern = regexp.MustCompile(`^(?i)(auto|[124]K|[1-9]\d*[xX×][1-9]\d*)$`)

// OfficialSkillsSettings 保存所有内置技能的业务设置（持久化在 .config/settings/official-skills.json）。
// 网关地址、代理访问密钥及宿主机本地路径/代理留在 ~/.api-proxy/official/connection.json。
type OfficialSkillsSettings struct {
	GenerateImage GenerateImageSkillSettings `json:"generateImage"`
	WebResearch   WebResearchSkillSettings   `json:"webResearch"`
	AgentFlow     AgentFlowSkillSettings     `json:"agentFlow,omitzero"`
}

// AgentFlowSkillSettings 控制原生接力；历史授权按每次读取时的设置判断。
type AgentFlowSkillSettings struct {
	NaturalRelay bool `json:"naturalRelay"`
	AutoResume   bool `json:"autoResume"`
	ShareImages  bool `json:"shareImages"`
	ShareHistory bool `json:"shareHistory"`
}

// GenerateImageSkillSettings 保存图片生成内置技能的默认生成参数。
type GenerateImageSkillSettings struct {
	Model   string `json:"model"`
	Size    string `json:"size"`
	Quality string `json:"quality"`
	Format  string `json:"format"`
	Count   int    `json:"count"`
}

// WebResearchSkillSettings 保存联网研究内置技能的默认模式、渠道与预算。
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

// DefaultOfficialSkillsSettings 返回内置技能的默认业务配置。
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

// NormalizeOfficialSkillsSettings 统一规范化内置技能业务设置。
func NormalizeOfficialSkillsSettings(settings OfficialSkillsSettings) OfficialSkillsSettings {
	settings.GenerateImage = NormalizeGenerateImageSkillSettings(settings.GenerateImage)
	settings.WebResearch = NormalizeWebResearchSkillSettings(settings.WebResearch)
	return settings
}

// UnmarshalJSON 拒绝未知字段与 null 子对象。
func (settings *OfficialSkillsSettings) UnmarshalJSON(data []byte) error {
	next := cloneOfficialSkillsSettings(*settings)
	input := struct {
		GenerateImage *GenerateImageSkillSettings `json:"generateImage"`
		WebResearch   *WebResearchSkillSettings   `json:"webResearch"`
		AgentFlow     *AgentFlowSkillSettings     `json:"agentFlow"`
	}{&next.GenerateImage, &next.WebResearch, &next.AgentFlow}
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	if input.GenerateImage == nil || input.WebResearch == nil || input.AgentFlow == nil {
		return fmt.Errorf("内置技能设置分组不能为 null")
	}
	*settings = next
	return nil
}

// ValidateGenerateImageSkillSettings 校验图片生成内置技能的业务参数。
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

// ValidateWebResearchSkillSettings 校验联网研究内置技能的模式、渠道和预算。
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

// ValidateOfficialSkillsSettings 校验全部内置技能的业务配置。
func ValidateOfficialSkillsSettings(settings OfficialSkillsSettings) error {
	if err := ValidateGenerateImageSkillSettings(settings.GenerateImage); err != nil {
		return fmt.Errorf("图片生成设置无效: %w", err)
	}
	if err := ValidateWebResearchSkillSettings(settings.WebResearch); err != nil {
		return fmt.Errorf("联网研究设置无效: %w", err)
	}
	return nil
}

func officialSkillsSettingsEqual(a, b OfficialSkillsSettings) bool {
	return a.GenerateImage == b.GenerateImage && a.WebResearch.equal(b.WebResearch) && a.AgentFlow == b.AgentFlow
}

// 未设置和空的允许渠道列表表示同一配置。
func (s WebResearchSkillSettings) equal(other WebResearchSkillSettings) bool {
	return s.Mode == other.Mode && s.Language == other.Language &&
		s.SearchID == other.SearchID && s.ReadID == other.ReadID &&
		s.Limit == other.Limit && s.Searches == other.Searches && s.Reads == other.Reads &&
		s.Seconds == other.Seconds && s.SaveSources == other.SaveSources &&
		slices.Equal(s.Channels, other.Channels)
}

func cloneOfficialSkillsSettings(settings OfficialSkillsSettings) OfficialSkillsSettings {
	settings.WebResearch.Channels = slices.Clone(settings.WebResearch.Channels)
	if settings.WebResearch.Channels == nil {
		settings.WebResearch.Channels = []string{}
	}
	return settings
}

// GetOfficialSkillsSettings 返回内置技能业务设置的深拷贝快照。
func (cm *ConfigManager) GetOfficialSkillsSettings() OfficialSkillsSettings {
	snapshot := cm.readSnapshot()
	return cloneOfficialSkillsSettings(snapshot.config.OfficialSkills)
}

// MigrateOfficialSkillsSettings 在同一写锁下判断默认值并迁移，避免覆盖管理台刚保存的设置。
func (cm *ConfigManager) MigrateOfficialSkillsSettings(legacy OfficialSkillsSettings) (bool, error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	current := cm.config.OfficialSkills
	next := current
	if current.GenerateImage == DefaultGenerateImageSkillSettings() {
		next.GenerateImage = NormalizeGenerateImageSkillSettings(legacy.GenerateImage)
	}
	if current.WebResearch.equal(DefaultWebResearchSkillSettings()) {
		next.WebResearch = NormalizeWebResearchSkillSettings(legacy.WebResearch)
	}
	return cm.saveOfficialSkillsLocked(next)
}

// UpdateOfficialSkillsSettings 写锁内复核读取时的业务设置，防止连接文件写入期间的并发更新被覆盖。
func (cm *ConfigManager) UpdateOfficialSkillsSettings(previous, next OfficialSkillsSettings) (bool, error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if !officialSkillsSettingsEqual(previous, cm.config.OfficialSkills) {
		return false, fmt.Errorf("内置技能设置已变化，请刷新后重试: %w", ErrConfigConflict)
	}
	return cm.saveOfficialSkillsLocked(NormalizeOfficialSkillsSettings(next))
}

// 连接单独变化时不重写网关配置。部分提交后只报告实际发布的业务域。
func (cm *ConfigManager) saveOfficialSkillsLocked(next OfficialSkillsSettings) (bool, error) {
	if officialSkillsSettingsEqual(cm.config.OfficialSkills, next) {
		return false, nil
	}
	candidate := cloneConfig(cm.config)
	candidate.OfficialSkills = next
	err := cm.saveConfigLocked(candidate)
	return officialSkillsSettingsEqual(cm.config.OfficialSkills, next), err
}

// ExtensionsSettings 管理项目 Skills 目录。
// SkillsDir 保存时仅接受绝对路径或空值；空值使用 <workspace>/skills。
// 加载阶段将旧的相对路径与 ~ 路径转换为绝对路径后回写。
type ExtensionsSettings struct {
	SkillsDir string `json:"skillsDir"`
}

// WorkspaceRoot 返回工作区根目录；在 backend-go/ 子目录启动时回退到上一级目录。
func WorkspaceRoot() (string, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("获取工作目录失败: %w", err)
	}
	workingDir = filepath.Clean(workingDir)
	if filepath.Base(workingDir) == "backend-go" {
		workingDir = filepath.Dir(workingDir)
	}
	return workingDir, nil
}

// NormalizeExtensionsSettings 清理扩展设置首尾空白。
func NormalizeExtensionsSettings(settings ExtensionsSettings) ExtensionsSettings {
	settings.SkillsDir = strings.TrimSpace(settings.SkillsDir)

	return settings
}

// ValidateExtensionsSettings 校验待保存的项目 Skills 绝对路径（允许留空）。
func ValidateExtensionsSettings(settings ExtensionsSettings) error {
	settings = NormalizeExtensionsSettings(settings)
	if strings.ContainsAny(settings.SkillsDir, "\r\n\x00") {
		return &ConfigError{Message: "Skills 目录路径不能包含控制字符"}
	}
	if settings.SkillsDir != "" {
		if !filepath.IsAbs(settings.SkillsDir) {
			return &ConfigError{Message: "Skills 目录必须填写绝对路径；留空使用工作区下的 skills/"}
		}
		resolved, err := ResolveSkillsDir(settings.SkillsDir)
		if err != nil {
			return err
		}
		if resolved == filepath.Dir(resolved) {
			return &ConfigError{Message: "Skills 目录不能设为文件系统根目录"}
		}
	}
	return nil
}

// ResolveSkillsDir 在运行时将 SkillsDir 解析为干净的绝对路径；空值使用 <workspaceRoot>/skills。
// 同时供加载阶段转换旧的相对路径与 ~ 路径；非空配置保存时必须是绝对路径。
func ResolveSkillsDir(skillsDir string) (string, error) {
	trimmed := strings.TrimSpace(skillsDir)
	if trimmed == "" {
		trimmed = "skills"
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", &ConfigError{Message: "Skills 目录路径不能包含控制字符"}
	}
	if strings.HasPrefix(trimmed, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("解析用户主目录失败: %w", err)
		}
		if trimmed == "~" {
			trimmed = home
		} else if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	root, err := WorkspaceRoot()
	if err != nil {
		return "", err
	}
	return filepath.Clean(filepath.Join(root, trimmed)), nil
}

// SamePath 判断两个已解析路径在当前平台上是否指向同一位置。
func SamePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
