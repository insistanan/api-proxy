package plugins

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/tidwall/gjson"
	"gopkg.in/yaml.v3"
	"insistanan/api-proxy/internal/clients/agentpaths"
)

var gitCommit = regexp.MustCompile(`^[a-f0-9]{40}$`)
var gitSegment = regexp.MustCompile(`^[A-Za-z0-9._@+\-]+$`)

func httpsSource(address string) (*url.URL, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("来源必须为无凭据的 HTTPS URL")
	}
	return parsed, nil
}

var protectedDSHPlugins = map[string]bool{
	"@deepseek-ai/dsh-plugin-manager": true, "@deepseek-ai/cordis-plugin-loader": true,
	"@deepseek-ai/cordis-plugin-include": true, "@deepseek-ai/dsh-api-gateway": true,
	"@deepseek-ai/dsh-host-webserver": true, "@deepseek-ai/dsh-client-modules": true,
	"@deepseek-ai/dsh-client-ui-settings-plugin-inventory": true, "@deepseek-ai/dsh-client-ui-plugin-manager": true,
	"@deepseek-ai/dsh-host-plugin-inventory": true, "@deepseek-ai/dsh-typert-registry": true,
	"@deepseek-ai/dsh-api-remotes": true, "@deepseek-ai/dsh-api-remote-access": true,
	"@deepseek-ai/cordis-plugin-timer": true, "@deepseek-ai/dsh-client-connection": true,
	"@deepseek-ai/dsh-host-frontend-static": true, "@deepseek-ai/dsh-tools": true, "@deepseek-ai/dsh-hmr": true,
}

func dshBundleProtection(packageDir string, pkg gjson.Result) (bool, error) {
	patches := pkg.Get("dsh.bundle.patch")
	paths := []gjson.Result{patches}
	if patches.IsArray() {
		paths = patches.Array()
	}
	if len(paths) == 0 {
		return false, fmt.Errorf("组合包没有 patch 文件")
	}
	for _, patch := range paths {
		if patch.Type != gjson.String || patch.String() == "" {
			return false, fmt.Errorf("组合包 patch 必须为路径字符串")
		}
		path := filepath.Join(packageDir, filepath.FromSlash(patch.String()))
		if err := agentpaths.Within(packageDir, path); err != nil {
			return false, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		if info.Size() > 4<<20 {
			return false, fmt.Errorf("组合包 patch 超过 4 MiB")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		document, err := dshPatch(raw)
		if err != nil {
			return false, err
		}
		protected, err := protectedDSHNode(document, 0)
		if err != nil || protected {
			return protected, err
		}
	}
	return false, nil
}

func protectedDSHNode(node *yaml.Node, depth int) (bool, error) {
	// YAML 别名不展开，避免递归循环；未核验的贡献不能被当作普通插件移除。
	if depth > 64 || node.Kind == yaml.AliasNode {
		return false, fmt.Errorf("组合包含 YAML 别名或嵌套过深，无法核验贡献")
	}
	if name := yamlField(node, "name"); name != nil && protectedDSHPlugins[name.Value] {
		return true, nil
	}
	for _, child := range node.Content {
		protected, err := protectedDSHNode(child, depth+1)
		if err != nil || protected {
			return protected, err
		}
	}
	return false, nil
}

func dshPlatformReason(pkg gjson.Result) string {
	platforms := pkg.Get("dsh.bundle.platforms")
	if !platforms.Exists() {
		return ""
	}
	if !platforms.IsArray() || len(platforms.Array()) == 0 {
		return "组合包 platforms 声明无效"
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	wsl := platform == "linux" && (os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "")
	matched := false
	for _, value := range platforms.Array() {
		if value.Type != gjson.String {
			return "组合包 platforms 声明无效"
		}
		if value.String() == platform || wsl && value.String() == "wsl" {
			matched = true
		}
	}
	if matched {
		return ""
	}
	return "组合包不支持当前后端平台: " + platform
}

func dshGitTarget(address, commit, subdir string) (string, error) {
	if !gitCommit.MatchString(commit) {
		return "", fmt.Errorf("Git 来源必须锁定 40 位小写 commit")
	}
	parsed, err := httpsSource(address)
	if err != nil {
		return "", err
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || !strings.HasSuffix(parsed.Path, ".git") {
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", fmt.Errorf("Git 来源 URL 不能带查询或片段")
		}
		address = strings.TrimSuffix(address, "/") + ".git"
	}
	target := "git+" + address + "#" + commit
	if subdir != "" {
		for _, segment := range strings.Split(subdir, "/") {
			if segment == "" || segment == "." || segment == ".." || !gitSegment.MatchString(segment) {
				return "", fmt.Errorf("Git 子目录必须为相对 POSIX 路径")
			}
		}
		target += "&path:/" + subdir
	}
	return target, nil
}
