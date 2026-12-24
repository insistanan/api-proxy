package builtinskills

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/config"
)

// Profile 表示管理台读写某个内置技能设置时的完整视图（连接 + 宿主机路径/代理 + 业务参数）。
// 其中连接与宿主机本地项落盘到 ~/.api-proxy/official/connection.json，
// 业务参数统一落盘到网关 .config/settings/official-skills.json。
type Profile struct {
	ConnectionFile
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
	ResearchDir string
}

// ConnectionFile 是 ~/.api-proxy/official/connection.json 的持久化结构。
// 只保留客户端访问网关所需连接凭据与宿主机本地路径/下载代理，业务设置归网关配置管理。
type ConnectionFile struct {
	Local         bool   `json:"local"`
	URL           string `json:"url"`
	Key           string `json:"key"`
	DownloadProxy string `json:"download_proxy"`
	SaveDir       string `json:"saveDir"`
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

func composeProfile(conn ConnectionFile, business config.OfficialSkillsSettings) Profile {
	return Profile{ConnectionFile: conn, GenerateImageSkillSettings: business.GenerateImage, WebResearchSkillSettings: business.WebResearch}
}

func validGatewayURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Scheme == "http" || u.Scheme == "https")
}

// 旧文件仅参与首次创建。两份文件校验完成后才提交业务设置，返回是否已有写入。
func migrateLegacyProfiles(conn *ConnectionFile, cfg *config.ConfigManager) (bool, error) {
	dir, err := officialDir()
	if err != nil {
		return false, err
	}
	business := config.DefaultOfficialSkillsSettings()
	found := false
	for _, id := range []string{"generate-image", "web-research"} {
		raw, err := filetxn.Read(filepath.Join(dir, id+".json"))
		if err != nil {
			return false, fmt.Errorf("读取旧版技能配置 %s.json: %w", id, err)
		}
		if raw == nil {
			continue
		}
		found = true
		p := &Profile{
			ConnectionFile:             ConnectionFile{Local: true},
			GenerateImageSkillSettings: config.DefaultGenerateImageSkillSettings(),
			WebResearchSkillSettings:   config.DefaultWebResearchSkillSettings(),
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return false, fmt.Errorf("解析旧版技能配置 %s.json: %w", id, err)
		}
		if p == nil {
			return false, fmt.Errorf("旧版技能配置 %s.json 必须是 JSON 对象", id)
		}
		if !p.Local {
			address := normalizeGatewayURL(p.URL)
			if !validGatewayURL(address) || strings.TrimSpace(p.Key) == "" {
				return false, fmt.Errorf("旧版技能配置 %s.json 的远程网关地址或密钥无效", id)
			}
			if !conn.Local && (conn.URL != address || conn.Key != p.Key) {
				return false, errors.New("两个旧版技能使用不同的远程连接，请先统一网关地址和密钥")
			}
			conn.Local, conn.URL, conn.Key = false, address, p.Key
		}
		switch id {
		case "generate-image":
			business.GenerateImage = p.GenerateImageSkillSettings
			conn.DownloadProxy = strings.TrimSpace(p.DownloadProxy)
		case "web-research":
			business.WebResearch = p.WebResearchSkillSettings
			if dir := strings.TrimSpace(p.SaveDir); dir != "" {
				conn.SaveDir, err = normalizeSaveDir(dir, false, "")
				if err != nil {
					return false, fmt.Errorf("旧版技能配置 %s.json: %w", id, err)
				}
			}
		}
	}
	if !found {
		return false, nil
	}
	return cfg.MigrateOfficialSkillsSettings(business)
}

func readConnection() (ConnectionFile, []byte, error) {
	path, err := connectionPath()
	if err != nil {
		return ConnectionFile{}, nil, err
	}
	raw, err := filetxn.Read(path)
	if err != nil {
		return ConnectionFile{}, nil, err
	}
	if raw == nil {
		return ConnectionFile{Local: true}, nil, nil
	}
	var conn *ConnectionFile
	if err := json.Unmarshal(raw, &conn); err != nil {
		return ConnectionFile{}, nil, fmt.Errorf("读取技能连接: %w", err)
	}
	if conn == nil {
		return ConnectionFile{}, nil, errors.New("技能连接配置必须是 JSON 对象")
	}
	return *conn, raw, nil
}

func (conn ConnectionFile) withLocal(local Local) ConnectionFile {
	if conn.Local {
		conn.URL, conn.Key = normalizeGatewayURL(local.URL), local.Key
		if strings.TrimSpace(conn.SaveDir) == "" {
			conn.SaveDir = local.ResearchDir
		}
	}
	return conn
}

func load(id string, local Local, business config.OfficialSkillsSettings) (Profile, []byte, error) {
	if id != "generate-image" && id != "web-research" {
		return Profile{}, nil, errors.New("该技能不使用网关连接设置")
	}
	conn, raw, err := readConnection()
	if err != nil {
		return Profile{}, nil, err
	}
	if raw == nil {
		return Profile{}, nil, errors.New("内置技能连接尚未初始化，请检查启动日志，修正配置后重启网关或重新安装技能")
	}
	return composeProfile(conn.withLocal(local), business), raw, nil
}

func (p Profile) business() config.OfficialSkillsSettings {
	return config.OfficialSkillsSettings{GenerateImage: p.GenerateImageSkillSettings, WebResearch: p.WebResearchSkillSettings}
}

// 两个表单共享同一修订；只改业务参数也会使旧草稿失效。
func (p Profile) edit(raw []byte) (Edit, error) {
	business, err := json.Marshal(p.business())
	if err != nil {
		return Edit{}, fmt.Errorf("计算内置技能设置版本失败: %w", err)
	}
	has := p.Key != ""
	p.Key = ""
	return Edit{Profile: p, Revision: filetxn.RevisionSet(raw, business), HasKey: has}, nil
}

// 两个编辑器共用用户目录下唯一的 connection.json。单文件锁不能保护跨文件的读取与提交。
var profileMu sync.RWMutex

func View(id string, local Local, cfg *config.ConfigManager) (Edit, error) {
	profileMu.RLock()
	defer profileMu.RUnlock()
	p, raw, err := load(id, local, cfg.GetOfficialSkillsSettings())
	if err != nil {
		return Edit{}, err
	}
	return p.edit(raw)
}

// Resolve 仅在读取和核对修订时持锁，不阻塞后续网络检查。
func Resolve(id string, local Local, cfg *config.ConfigManager, input Edit) (Profile, error) {
	profileMu.RLock()
	defer profileMu.RUnlock()
	p, _, err := resolve(id, local, cfg.GetOfficialSkillsSettings(), input)
	return p, err
}

func resolve(id string, local Local, business config.OfficialSkillsSettings, input Edit) (Profile, []byte, error) {
	if input.Revision == "" {
		return Profile{}, nil, filetxn.ErrRevisionRequired
	}
	prev, raw, err := load(id, local, business)
	if err != nil {
		return Profile{}, nil, err
	}
	current, err := prev.edit(raw)
	if err != nil {
		return Profile{}, nil, err
	}
	if input.Revision != current.Revision {
		return Profile{}, nil, filetxn.ErrConflict
	}
	p := input.Profile
	if p.Local {
		p.URL, p.Key = local.URL, local.Key
	}
	p.URL = normalizeGatewayURL(p.URL)
	if !validGatewayURL(p.URL) {
		return Profile{}, nil, errors.New("请填写有效的网关根地址")
	}
	if p.Key == "" && !p.Local && !prev.Local && p.URL == prev.URL {
		p.Key = prev.Key
	}
	if strings.TrimSpace(p.Key) == "" {
		return Profile{}, nil, errors.New("请配置代理访问密钥")
	}

	// 保留另一项内置技能的宿主机与业务字段，避免保存其一时清空另一项。
	switch id {
	case "generate-image":
		p.SaveDir = prev.SaveDir
		p.DownloadProxy = strings.TrimSpace(p.DownloadProxy)
		p.WebResearchSkillSettings = prev.WebResearchSkillSettings
		img := config.NormalizeGenerateImageSkillSettings(p.GenerateImageSkillSettings)
		if err := config.ValidateGenerateImageSkillSettings(img); err != nil {
			return Profile{}, nil, err
		}
		p.GenerateImageSkillSettings = img
	case "web-research":
		p.DownloadProxy = prev.DownloadProxy
		p.GenerateImageSkillSettings = prev.GenerateImageSkillSettings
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

const businessFile = "settings/official-skills.json"

// Save 先核对并提交连接，再提交业务设置。只有实际写入的文件才计入部分提交。
func Save(id string, local Local, cfg *config.ConfigManager, input Edit) (Edit, error) {
	profileMu.Lock()
	defer profileMu.Unlock()
	previous := cfg.GetOfficialSkillsSettings()
	p, raw, err := resolve(id, local, previous, input)
	if err != nil {
		return Edit{}, err
	}
	path, nextRaw, connErr := writeConnection(raw, p.ConnectionFile)
	if connErr != nil && !filetxn.Committed(connErr) {
		return Edit{}, connErr
	}
	next := p.business()
	next.AgentFlow = previous.AgentFlow
	updated, cfgErr := cfg.UpdateOfficialSkillsSettings(previous, next)
	if err := errors.Join(connErr, cfgErr); err != nil {
		var files []string
		if !bytes.Equal(raw, nextRaw) {
			files = append(files, path)
		}
		if updated {
			files = append(files, businessFile)
		}
		if len(files) == 0 {
			return Edit{}, err
		}
		return Edit{}, &filetxn.CommitError{Files: files, Err: err}
	}
	return p.edit(nextRaw)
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
	return path, next, filetxn.Commit(filetxn.Change{Path: path, Previous: prevRaw, Next: next, NoBackup: true})
}

// EnsureLocalConnection 在启动、初始化设置完成或安装技能时同步本机 connection.json。
// 若连接文件尚不存在且网关已具备本机地址与访问密钥，自动创建（并一次性继承旧版 <id>.json）；
// 若已存在且为 local 模式，则按需同步最新的地址、密钥与默认研究目录。
func EnsureLocalConnection(local Local, cfgManager *config.ConfigManager) error {
	if strings.TrimSpace(local.URL) == "" || strings.TrimSpace(local.Key) == "" {
		return nil
	}
	profileMu.Lock()
	defer profileMu.Unlock()
	prev, raw, err := readConnection()
	if err != nil {
		return err
	}
	next := prev.withLocal(local)
	if raw != nil {
		if next == prev {
			return nil
		}
		_, _, err = writeConnection(raw, next)
		return err
	}

	migrated, err := migrateLegacyProfiles(&next, cfgManager)
	if err != nil {
		err = fmt.Errorf("迁移旧版技能设置失败: %w", err)
	} else {
		_, _, err = writeConnection(nil, next)
	}
	if err != nil && migrated {
		files := []string{businessFile}
		var partial *filetxn.CommitError
		if errors.As(err, &partial) {
			files = append(files, partial.Files...)
		}
		return &filetxn.CommitError{Files: files, Err: err}
	}
	return err
}
