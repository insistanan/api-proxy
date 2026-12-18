package config

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/joho/godotenv"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

var (
	ErrLoginAlreadyConfigured = errors.New("浏览器控制台密码已设置，请使用新密码登录")
	ErrLoginSetupUnauthorized = errors.New("已有代理密钥或浏览器密码验证失败")
	ErrLoginKeyInvalid        = errors.New("新密码须为 12 至 256 个字符，不能含控制字符、首尾空格或与代理密钥相同；生产模式不能使用公开示例值")
	ErrAccessKeyInvalid       = errors.New("代理 API 密钥不能为空、超过 256 个字符、含控制字符或首尾空格；生产模式不能使用公开示例值")
)

type loginKeyState struct {
	mu        sync.RWMutex
	value     string
	accessKey string
	path      string
}

// credentials 与已有快照共享同步状态，首次设置后立即生效。
func (c *EnvConfig) credentials() (string, string) {
	if c.loginKeyState == nil {
		return c.ProxyAccessKey, c.ProxyLoginKey
	}
	c.loginKeyState.mu.RLock()
	defer c.loginKeyState.mu.RUnlock()
	return c.credentialsLocked()
}

func (c *EnvConfig) credentialsLocked() (string, string) {
	access, login := c.ProxyAccessKey, c.ProxyLoginKey
	if c.loginKeyState.accessKey != "" {
		access = c.loginKeyState.accessKey
	}
	if c.loginKeyState.value != "" {
		login = c.loginKeyState.value
	}
	return access, login
}

func (c *EnvConfig) AccessKey() string {
	access, _ := c.credentials()
	return access
}

func (c *EnvConfig) LoginKey() string {
	_, login := c.credentials()
	return login
}

func loginDotEnvPath(paths []string) (string, error) {
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("无法访问环境文件: %w", err)
		}
	}
	return paths[len(paths)-1], nil
}

// SetupLoginKey 补齐缺失凭据；已有凭据必须验证，不能借此重置密码。
func (c *EnvConfig) SetupLoginKey(accessKey, loginKey string) error {
	state := c.loginKeyState
	if state == nil || state.path == "" {
		return fmt.Errorf("未初始化登录配置存储路径")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	oldAccess, oldLogin := c.credentialsLocked()
	if oldAccess != "" && oldLogin != "" {
		return ErrLoginAlreadyConfigured
	}
	if (oldAccess != "" && subtle.ConstantTimeCompare([]byte(accessKey), []byte(oldAccess)) != 1) ||
		(oldLogin != "" && subtle.ConstantTimeCompare([]byte(loginKey), []byte(oldLogin)) != 1) {
		return ErrLoginSetupUnauthorized
	}
	if oldAccess == "" && (accessKey == "" || utf8.RuneCountInString(accessKey) > 256 || strings.TrimSpace(accessKey) != accessKey || strings.ContainsFunc(accessKey, unicode.IsControl) || (c.IsProduction() && isPublicExampleCredential(accessKey))) {
		return ErrAccessKeyInvalid
	}
	if loginKey == accessKey || (oldLogin == "" && (utf8.RuneCountInString(loginKey) < 12 || utf8.RuneCountInString(loginKey) > 256 || strings.TrimSpace(loginKey) != loginKey || strings.ContainsFunc(loginKey, unicode.IsControl) || (c.IsProduction() && isPublicExampleCredential(loginKey)))) {
		return ErrLoginKeyInvalid
	}
	before, err := os.ReadFile(state.path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("读取 .env 失败: %w", err)
	}
	existed := err == nil
	updates := map[string]string{}
	if oldAccess == "" {
		updates["PROXY_ACCESS_KEY"] = accessKey
	}
	if oldLogin == "" {
		updates["PROXY_LOGIN_KEY"] = loginKey
	}
	after, err := withCredentials(before, updates)
	if err != nil {
		return err
	}
	err = atomicfile.Write(state.path, after, atomicfile.Options{BeforeReplace: func() error {
		latest, readErr := os.ReadFile(state.path)
		if readErr != nil && !os.IsNotExist(readErr) {
			return fmt.Errorf("核对 .env 失败: %w", readErr)
		}
		if existed != (readErr == nil) || !bytes.Equal(before, latest) {
			return fmt.Errorf(".env 已被其他进程修改，请重新加载页面后重试")
		}
		return nil
	}})
	if err == nil || atomicfile.IsCommitted(err) {
		state.accessKey, state.value = accessKey, loginKey
	}
	if err != nil {
		return fmt.Errorf("保存凭据失败: %w", err)
	}
	return nil
}

func withCredentials(before []byte, updates map[string]string) ([]byte, error) {
	values, err := godotenv.Unmarshal(string(before))
	if err != nil {
		return nil, fmt.Errorf("解析 .env 失败，请先修复文件格式")
	}
	text := string(before)
	ending := "\r\n"
	if strings.Contains(text, "\n") && !strings.Contains(text, "\r\n") {
		ending = "\n"
	}
	// 固定顺序，使新文件与默认配置保持一致。
	for _, name := range []string{"PROXY_ACCESS_KEY", "PROXY_LOGIN_KEY"} {
		key, update := updates[name]
		if !update {
			continue
		}
		if values[name] != "" {
			return nil, fmt.Errorf(".env 已存在浏览器密码或代理密钥（%s），请重启后再设置", name)
		}
		line := name + "='" + strings.ReplaceAll(key, "'", `\'`) + "'"
		parsed, parseErr := godotenv.Unmarshal(line)
		if parseErr != nil || parsed[name] != key {
			return nil, fmt.Errorf("凭据含 .env 无法无损保存的字符组合，请换用其他值")
		}
		pattern := regexp.MustCompile(`(?m)^[\t ]*(?:export[\t ]+)?` + name + `[\t ]*=[^\r\n]*\r?$`)
		if pattern.MatchString(text) {
			text = pattern.ReplaceAllStringFunc(text, func(old string) string {
				if strings.HasSuffix(old, "\r") {
					return line + "\r"
				}
				return line
			})
		} else {
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += ending
			}
			text += line + ending
		}
	}
	parsed, err := godotenv.Unmarshal(text)
	if err != nil {
		return nil, fmt.Errorf(".env 格式无法安全更新，请手动配置")
	}
	for name, key := range updates {
		if parsed[name] != key {
			return nil, fmt.Errorf(".env 凭据无法安全更新，请手动配置")
		}
	}
	for name, value := range values {
		if _, updated := updates[name]; !updated && parsed[name] != value {
			return nil, fmt.Errorf("保存凭据会影响其他 .env 配置，请手动配置")
		}
	}
	return []byte(text), nil
}
