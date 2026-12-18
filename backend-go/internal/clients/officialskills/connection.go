package officialskills

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/config"
)

const DefaultImageModel = config.DefaultOfficialImageModel

// Profile 表示管理台读写某个官方技能设置时的完整视图（连接 + 宿主机路径/代理 + 业务参数）。
// 其中连接与宿主机本地项落盘到 ~/.api-proxy/official/connection.json，
// 业务参数统一落盘到网关 .config/settings/official-skills.json。
type Profile struct {
	Local         bool   `json:"local"`
	URL           string `json:"url"`
	Key           string `json:"key"`
	DownloadProxy string `json:"download_proxy"`
	SaveDir       string `json:"saveDir"`
	config.GenerateImageSkillSettings
	config.WebResearchSkillSettings
}

type Edit struct {
	Profile
	Revision string `json:"revision"`
	HasKey   bool   `json:"hasKey"`
}

type Local struct {
	URL, Key    string
	Models      []string
	ResearchDir string
}

// ConnectionFile 是 ~/.api-proxy/official/connection.json 的持久化结构。
// 只保留客户端访问网关所需连接凭据与宿主机本地路径/下载代理，业务设置归网关配置管理。
type ConnectionFile struct {
	Local         bool   `json:"local"`
	URL           string `json:"url"`
	Key           string `json:"key"`
	DownloadProxy string `json:"download_proxy,omitempty"`
	SaveDir       string `json:"saveDir,omitempty"`
}

func isValidSkillID(id string) bool {
	return slices.ContainsFunc(Catalog, func(p Package) bool { return p.ID == id })
}

func normalizeGatewayURL(raw string) string {
	return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(raw), "/"), "/v1")
}

func officialDir() (string, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".api-proxy", "official"), nil
}

func connectionPath() (string, error) {
	dir, err := officialDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "connection.json"), nil
}

func legacyProfilePath(id string) (string, error) {
	if !isValidSkillID(id) {
		return "", errors.New("未知官方技能")
	}
	dir, err := officialDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

func defaultProfileSkeleton() Profile {
	return Profile{
		Local:                      true,
		GenerateImageSkillSettings: config.DefaultGenerateImageSkillSettings(),
		WebResearchSkillSettings:   config.DefaultWebResearchSkillSettings(),
	}
}

func composeProfile(conn ConnectionFile, business config.OfficialSkillsSettings) Profile {
	return Profile{
		Local:                      conn.Local,
		URL:                        conn.URL,
		Key:                        conn.Key,
		DownloadProxy:              conn.DownloadProxy,
		SaveDir:                    conn.SaveDir,
		GenerateImageSkillSettings: config.NormalizeGenerateImageSkillSettings(business.GenerateImage),
		WebResearchSkillSettings:   config.NormalizeWebResearchSkillSettings(business.WebResearch),
	}
}

// readLegacyProfiles 读取全部已存在的旧版 ~/.api-proxy/official/<id>.json。
// 文件不存在时跳过，真实读取或 JSON 解析失败显式报错。
func readLegacyProfiles() (map[string]Profile, error) {
	profiles := make(map[string]Profile, len(Catalog))
	for _, pkg := range Catalog {
		path, err := legacyProfilePath(pkg.ID)
		if err != nil {
			return nil, err
		}
		raw, err := filetxn.Read(path)
		if err != nil {
			return nil, fmt.Errorf("读取旧版技能配置 %s.json: %w", pkg.ID, err)
		}
		if raw == nil {
			continue
		}
		p := defaultProfileSkeleton()
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("解析旧版技能配置 %s.json: %w", pkg.ID, err)
		}
		profiles[pkg.ID] = p
	}
	return profiles, nil
}

// mergeLegacyConnection 合并旧版单技能文件中的共享连接与宿主机字段，
// 避免首次保存某一项技能时丢失另一项旧文件中的 saveDir 或 download_proxy。
func mergeLegacyConnection(base ConnectionFile, preferredID string, legacy map[string]Profile) ConnectionFile {
	conn := base
	applyConn := func(p Profile) {
		conn.Local = p.Local
		conn.URL = normalizeGatewayURL(p.URL)
		conn.Key = p.Key
	}
	if p, ok := legacy[preferredID]; ok {
		applyConn(p)
	} else {
		for _, pkg := range Catalog {
			if p, ok := legacy[pkg.ID]; ok && !p.Local && strings.TrimSpace(p.URL) != "" && strings.TrimSpace(p.Key) != "" {
				applyConn(p)
				break
			}
		}
	}
	if p, ok := legacy["generate-image"]; ok && strings.TrimSpace(p.DownloadProxy) != "" {
		conn.DownloadProxy = strings.TrimSpace(p.DownloadProxy)
	}
	if p, ok := legacy["web-research"]; ok && strings.TrimSpace(p.SaveDir) != "" {
		conn.SaveDir = strings.TrimSpace(p.SaveDir)
	}
	return conn
}

func readConnection(id string, local Local) (ConnectionFile, []byte, map[string]Profile, error) {
	if !isValidSkillID(id) {
		return ConnectionFile{}, nil, nil, errors.New("未知官方技能")
	}
	connFilePath, err := connectionPath()
	if err != nil {
		return ConnectionFile{}, nil, nil, err
	}
	connRaw, err := filetxn.Read(connFilePath)
	if err != nil {
		return ConnectionFile{}, nil, nil, err
	}
	conn := ConnectionFile{Local: true}
	var legacy map[string]Profile
	if connRaw != nil {
		if err := json.Unmarshal(connRaw, &conn); err != nil {
			return ConnectionFile{}, nil, nil, fmt.Errorf("读取技能连接: %w", err)
		}
	} else {
		legacy, err = readLegacyProfiles()
		if err != nil {
			return ConnectionFile{}, nil, nil, err
		}
		conn = mergeLegacyConnection(conn, id, legacy)
	}
	if conn.Local {
		conn.URL, conn.Key = normalizeGatewayURL(local.URL), local.Key
		if strings.TrimSpace(conn.SaveDir) == "" && local.ResearchDir != "" {
			conn.SaveDir = local.ResearchDir
		}
	}
	return conn, connRaw, legacy, nil
}

func load(id string, local Local, business config.OfficialSkillsSettings) (Profile, []byte, error) {
	conn, connRaw, legacy, err := readConnection(id, local)
	if err != nil {
		return Profile{}, nil, err
	}
	p := composeProfile(conn, business)
	// 若尚未生成 connection.json 且网关仍为默认业务配置，优先回显旧版 <id>.json 便于平滑衔接。
	if connRaw == nil {
		if old, ok := legacy[id]; ok {
			if id == "generate-image" && business.GenerateImage == config.DefaultGenerateImageSkillSettings() {
				migrated := config.NormalizeGenerateImageSkillSettings(old.GenerateImageSkillSettings)
				if config.ValidateGenerateImageSkillSettings(migrated) == nil {
					p.GenerateImageSkillSettings = migrated
				}
			}
			if id == "web-research" && webResearchEqualDefault(business.WebResearch) {
				migrated := config.NormalizeWebResearchSkillSettings(old.WebResearchSkillSettings)
				if config.ValidateWebResearchSkillSettings(migrated) == nil {
					p.WebResearchSkillSettings = migrated
				}
			}
		}
	}
	if id == "generate-image" && strings.TrimSpace(p.Model) == "" {
		p.Model = DefaultImageModel
	}
	return p, connRaw, nil
}

func webResearchEqualDefault(wr config.WebResearchSkillSettings) bool {
	def := config.DefaultWebResearchSkillSettings()
	return wr.Mode == def.Mode &&
		wr.Language == def.Language &&
		wr.SearchID == def.SearchID &&
		wr.ReadID == def.ReadID &&
		wr.Limit == def.Limit &&
		wr.Searches == def.Searches &&
		wr.Reads == def.Reads &&
		wr.Seconds == def.Seconds &&
		wr.SaveSources == def.SaveSources &&
		slices.Equal(wr.Channels, def.Channels)
}

func editFromProfile(p Profile, raw []byte) Edit {
	has := p.Key != ""
	p.Key = ""
	return Edit{Profile: p, Revision: filetxn.Revision(raw), HasKey: has}
}

func View(id string, local Local, business config.OfficialSkillsSettings) (Edit, error) {
	p, raw, err := load(id, local, business)
	if err != nil {
		return Edit{}, err
	}
	return editFromProfile(p, raw), nil
}

func Resolve(id string, local Local, business config.OfficialSkillsSettings, input Edit) (Profile, []byte, error) {
	prev, raw, err := load(id, local, business)
	if err != nil {
		return Profile{}, nil, err
	}
	if err := filetxn.CheckRevision(input.Revision, raw); err != nil {
		return Profile{}, nil, err
	}
	p := input.Profile
	if p.Local {
		p.URL, p.Key = local.URL, local.Key
	}
	p.URL = normalizeGatewayURL(p.URL)
	u, err := url.Parse(p.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return Profile{}, nil, errors.New("请填写有效的网关根地址")
	}
	if p.Key == "" && !p.Local && !prev.Local && p.URL == prev.URL {
		p.Key = prev.Key
	}
	if strings.TrimSpace(p.Key) == "" {
		return Profile{}, nil, errors.New("请配置代理访问密钥")
	}

	// 保留另一项官方技能的宿主机与业务字段，避免保存其一时清空另一项。
	switch id {
	case "generate-image":
		p.SaveDir = prev.SaveDir
		p.DownloadProxy = strings.TrimSpace(p.DownloadProxy)
		p.WebResearchSkillSettings = config.NormalizeWebResearchSkillSettings(business.WebResearch)
		img := config.NormalizeGenerateImageSkillSettings(p.GenerateImageSkillSettings)
		if err := config.ValidateGenerateImageSkillSettings(img); err != nil {
			return Profile{}, nil, err
		}
		p.GenerateImageSkillSettings = img
	case "web-research":
		p.DownloadProxy = prev.DownloadProxy
		p.GenerateImageSkillSettings = config.NormalizeGenerateImageSkillSettings(business.GenerateImage)
		wr := config.NormalizeWebResearchSkillSettings(p.WebResearchSkillSettings)
		if err := config.ValidateWebResearchSkillSettings(wr); err != nil {
			return Profile{}, nil, err
		}
		p.WebResearchSkillSettings = wr
		saveDir, err := normalizeSaveDir(p.SaveDir, p.Local, local.ResearchDir)
		if err != nil {
			return Profile{}, nil, err
		}
		p.SaveDir = saveDir
	}
	return p, raw, nil
}

func normalizeSaveDir(raw string, isLocal bool, defaultDir string) (string, error) {
	dir := strings.TrimSpace(raw)
	if dir == "" && isLocal && defaultDir != "" {
		dir = defaultDir
	}
	if dir == "" {
		return "", nil
	}
	if strings.ContainsAny(dir, "\r\n\x00") {
		return "", errors.New("资料保存目录路径不能包含控制字符")
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("资料保存目录请填写绝对路径")
	}
	cleaned := filepath.Clean(dir)
	if cleaned == filepath.Dir(cleaned) {
		return "", errors.New("资料保存目录不能设为文件系统根目录")
	}
	return cleaned, nil
}

// Save 保存官方技能配置：
// 先校验并写入带乐观锁的 ~/.api-proxy/official/connection.json，再写入网关 .config/settings/official-skills.json。
// 连接文件未提交前失败保持两端不变；连接文件已提交而网关配置失败时返回 *filetxn.CommitError 告知已部分提交。
func Save(id string, local Local, cfgManager *config.ConfigManager, input Edit) (Edit, error) {
	p, raw, err := Resolve(id, local, cfgManager.GetOfficialSkillsSettings(), input)
	if err != nil {
		return Edit{}, err
	}
	connPath, nextRaw, connErr := writeConnection(raw, ConnectionFile{
		Local:         p.Local,
		URL:           p.URL,
		Key:           p.Key,
		DownloadProxy: p.DownloadProxy,
		SaveDir:       p.SaveDir,
	})
	if connErr != nil && !filetxn.Committed(connErr) {
		return Edit{}, connErr
	}

	var cfgErr error
	switch id {
	case "generate-image":
		cfgErr = cfgManager.UpdateGenerateImageSkillSettings(p.GenerateImageSkillSettings)
	case "web-research":
		cfgErr = cfgManager.UpdateWebResearchSkillSettings(p.WebResearchSkillSettings)
	}
	if cfgErr != nil {
		return Edit{}, &filetxn.CommitError{Files: []string{connPath}, Err: errors.Join(connErr, cfgErr)}
	}
	if connErr != nil {
		return Edit{}, connErr
	}
	return editFromProfile(p, nextRaw), nil
}

func writeConnection(prevRaw []byte, conn ConnectionFile) (string, []byte, error) {
	path, err := connectionPath()
	if err != nil {
		return "", nil, err
	}
	next, err := json.MarshalIndent(conn, "", "  ")
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", nil, err
	}
	return path, next, filetxn.Replace(path, prevRaw, next, "", 0o600)
}

// EnsureLocalConnection 在启动、初始化设置完成或安装技能时同步本机 connection.json。
// 若连接文件尚不存在且网关已具备本机地址与访问密钥，自动创建（并一次性继承旧版 <id>.json）；
// 若已存在且为 local 模式，则按需同步最新的地址、密钥与默认研究目录。
func EnsureLocalConnection(local Local, cfgManager *config.ConfigManager) error {
	if strings.TrimSpace(local.URL) == "" || strings.TrimSpace(local.Key) == "" {
		return nil
	}
	path, err := connectionPath()
	if err != nil {
		return err
	}
	connRaw, err := filetxn.Read(path)
	if err != nil {
		return err
	}
	if connRaw != nil {
		var prev ConnectionFile
		if err := json.Unmarshal(connRaw, &prev); err != nil {
			return fmt.Errorf("读取技能连接: %w", err)
		}
		if !prev.Local {
			return nil
		}
		next := prev
		next.URL = normalizeGatewayURL(local.URL)
		next.Key = local.Key
		if strings.TrimSpace(next.SaveDir) == "" && local.ResearchDir != "" {
			next.SaveDir = local.ResearchDir
		}
		if next == prev {
			return nil
		}
		_, _, err := writeConnection(connRaw, next)
		return err
	}

	legacy, err := readLegacyProfiles()
	if err != nil {
		return err
	}
	conn := mergeLegacyConnection(ConnectionFile{
		Local:   true,
		URL:     normalizeGatewayURL(local.URL),
		Key:     local.Key,
		SaveDir: local.ResearchDir,
	}, "", legacy)
	if conn.Local {
		conn.URL = normalizeGatewayURL(local.URL)
		conn.Key = local.Key
	}

	if cfgManager != nil && len(legacy) > 0 {
		if err := migrateLegacyBusinessSettings(cfgManager, legacy); err != nil {
			return err
		}
	}
	_, _, err = writeConnection(nil, conn)
	return err
}

func migrateLegacyBusinessSettings(cfgManager *config.ConfigManager, legacy map[string]Profile) error {
	current := cfgManager.GetOfficialSkillsSettings()
	next := current
	changed := false
	if old, ok := legacy["generate-image"]; ok && current.GenerateImage == config.DefaultGenerateImageSkillSettings() {
		migrated := config.NormalizeGenerateImageSkillSettings(old.GenerateImageSkillSettings)
		if config.ValidateGenerateImageSkillSettings(migrated) == nil && migrated != current.GenerateImage {
			next.GenerateImage = migrated
			changed = true
		}
	}
	if old, ok := legacy["web-research"]; ok && webResearchEqualDefault(current.WebResearch) {
		migrated := config.NormalizeWebResearchSkillSettings(old.WebResearchSkillSettings)
		if config.ValidateWebResearchSkillSettings(migrated) == nil && !webResearchEqualDefault(migrated) {
			next.WebResearch = migrated
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return cfgManager.UpdateOfficialSkillsSettings(next)
}
