package officialskills

import (
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/clients/filetxn"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const DefaultImageModel = "gpt-image-2"

type Profile struct {
	Local         bool     `json:"local"`
	URL           string   `json:"url"`
	Key           string   `json:"key"`
	Model         string   `json:"model"`
	DownloadProxy string   `json:"download_proxy"`
	Size          string   `json:"size"`
	Quality       string   `json:"quality"`
	Format        string   `json:"format"`
	Count         int      `json:"count"`
	Mode          string   `json:"mode"`
	Language      string   `json:"language"`
	SearchID      string   `json:"searchId"`
	ReadID        string   `json:"readId"`
	Channels      []string `json:"channels"`
	Limit         int      `json:"limit"`
	Searches      int      `json:"searches"`
	Reads         int      `json:"reads"`
	Seconds       int      `json:"seconds"`
	SaveSources   bool     `json:"saveSources"`
	SaveDir       string   `json:"saveDir"`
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

func profilePath(id string) (string, error) {
	if !slices.ContainsFunc(Catalog, func(p Package) bool { return p.ID == id }) {
		return "", errors.New("未知官方技能")
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".api-proxy", "official", id+".json"), nil
}

func load(id string, local Local) (Profile, []byte, error) {
	path, err := profilePath(id)
	if err != nil {
		return Profile{}, nil, err
	}
	raw, err := filetxn.Read(path)
	if err != nil {
		return Profile{}, nil, err
	}
	p := Profile{Local: true, Count: 1, Channels: []string{}, Mode: "standard", Limit: 5, Searches: 8, Reads: 8, Seconds: 180}
	if raw != nil {
		if err := json.Unmarshal(raw, &p); err != nil {
			return Profile{}, nil, fmt.Errorf("读取技能连接: %w", err)
		}
	}
	if id == "generate-image" && strings.TrimSpace(p.Model) == "" {
		p.Model = DefaultImageModel
	}
	if p.Local {
		p.URL, p.Key = local.URL, local.Key
		if id == "web-research" && strings.TrimSpace(p.SaveDir) == "" && local.ResearchDir != "" {
			p.SaveDir = local.ResearchDir
		}
	}
	return p, raw, nil
}

func View(id string, local Local) (Edit, error) {
	p, raw, err := load(id, local)
	has := p.Key != ""
	p.Key = ""
	return Edit{p, filetxn.Revision(raw), has}, err
}

func Resolve(id string, local Local, input Edit) (Profile, []byte, error) {
	prev, raw, err := load(id, local)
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
	p.URL = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(p.URL), "/"), "/v1")
	u, err := url.Parse(p.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return Profile{}, nil, errors.New("请填写有效的网关根地址")
	}
	if p.Key == "" && !p.Local && !prev.Local && p.URL == prev.URL {
		p.Key = prev.Key
	}
	if strings.TrimSpace(p.Key) == "" {
		return Profile{}, nil, errors.New("请配置代理访问密钥")
	}
	if id == "generate-image" && (p.Count < 1 || p.Count > 10) {
		return Profile{}, nil, errors.New("图片数量须为 1 至 10")
	}
	if id == "web-research" {
		if p.Limit < 1 || p.Searches < 1 || p.Reads < 1 || p.Seconds < 1 || !slices.Contains([]string{"quick", "standard", "deep", "explore"}, p.Mode) {
			return Profile{}, nil, errors.New("请检查研究模式与预算")
		}
		for _, ch := range []string{p.SearchID, p.ReadID} {
			if ch != "" && len(p.Channels) > 0 && !slices.Contains(p.Channels, ch) {
				return Profile{}, nil, errors.New("首选渠道必须在允许范围内")
			}
		}
		p.SaveDir = strings.TrimSpace(p.SaveDir)
		if p.SaveDir == "" && p.Local && local.ResearchDir != "" {
			p.SaveDir = local.ResearchDir
		}
		if p.SaveDir != "" {
			if strings.ContainsAny(p.SaveDir, "\r\n\x00") {
				return Profile{}, nil, errors.New("资料保存目录路径不能包含控制字符")
			}
			if !filepath.IsAbs(p.SaveDir) {
				return Profile{}, nil, errors.New("资料保存目录请填写绝对路径")
			}
			cleaned := filepath.Clean(p.SaveDir)
			if cleaned == filepath.Dir(cleaned) {
				return Profile{}, nil, errors.New("资料保存目录不能设为文件系统根目录")
			}
			p.SaveDir = cleaned
		}
	}
	return p, raw, nil
}

func Save(id string, local Local, input Edit) error {
	p, raw, err := Resolve(id, local, input)
	if err != nil {
		return err
	}
	path, err := profilePath(id)
	if err != nil {
		return err
	}
	next, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return filetxn.Replace(path, raw, next, "", 0600)
}

func Refresh(id string, local Local) error {
	p, raw, err := load(id, local)
	if err != nil || raw == nil || !p.Local {
		return err
	}
	var prev Profile
	if err := json.Unmarshal(raw, &prev); err != nil {
		return err
	}
	if prev.Key == p.Key && prev.URL == p.URL && prev.Model == p.Model && prev.SaveDir == p.SaveDir {
		return nil
	}
	return Save(id, local, Edit{Profile: p, Revision: filetxn.Revision(raw)})
}
