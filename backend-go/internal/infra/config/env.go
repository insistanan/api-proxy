package config

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/joho/godotenv"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

// EnvConfig 集中承载环境变量或 .env 中的启动级配置。
// 请求与日志策略由 Current 从持久化设置读取；其余内部策略使用默认值。
type EnvConfig struct {
	Port           int
	Env            string
	ProxyAccessKey string `json:"-"`
	ProxyLoginKey  string `json:"-"`
	loginKeyState  *loginKeyState
	EnableWebUI    bool
	LogLevel       string
	LogFormat      string
	LogToConsole   bool

	// 以下字段保留内部默认值；请求与日志策略由 Current 从设置快照覆盖，不再逐次读取旧 env。
	EnableRequestLogs           bool
	EnableResponseLogs          bool
	LogCaptureMode              string
	LogBodyLimitKB              int
	QuietPollingLogs            bool
	RawLogOutput                bool
	SSEDebugLevel               string
	RewriteResponseModel        bool
	CorrectResponsesInputTokens bool

	RequestTimeout             int
	MaxRequestBodySize         int64
	EnableCORS                 bool
	CORSOrigin                 string
	ResponseHeaderTimeout      int
	HighReasoningHeaderTimeout int
	StreamIdleTimeout          int
	StreamContentIdleTimeout   int

	// 指标始终持久化；日志库路径固定 logger.DefaultDBPath，不再是配置项。
	MetricsWindowSize       int
	MetricsFailureThreshold float64

	MetricsRetentionDays int
	settingsProvider     func() GatewaySettings
}

// DefaultEnvConfig 返回独立默认配置，不读取进程环境；运行时策略和测试夹具均可复用。
func DefaultEnvConfig() *EnvConfig {
	// 网关策略默认值以 DefaultGatewaySettings 为唯一来源，避免与持久化设置各写一份。
	defaults := DefaultGatewaySettings()

	return &EnvConfig{
		loginKeyState: &loginKeyState{},
		// 核心外部环境变量
		Port:           3000,
		Env:            "production",
		ProxyAccessKey: "",
		EnableWebUI:    true,
		LogLevel:       "info",
		LogFormat:      "text",
		LogToConsole:   false,

		// 日志与调试：根据 LogLevel 或稳态默认值自动决定
		EnableRequestLogs:           defaults.EnableRequestLogs,
		EnableResponseLogs:          defaults.EnableResponseLogs,
		LogCaptureMode:              defaults.LogCaptureMode,
		LogBodyLimitKB:              defaults.LogBodyLimitKB,
		QuietPollingLogs:            true, // 非 debug 模式下静默轮询日志
		RawLogOutput:                false,
		SSEDebugLevel:               "off",
		RewriteResponseModel:        false,
		CorrectResponsesInputTokens: true, // 核心 input_tokens 校正始终开启

		// 网络与请求体限制常量
		RequestTimeout:             defaults.RequestTimeout,
		MaxRequestBodySize:         defaults.MaxRequestBodySizeMB * 1024 * 1024,
		EnableCORS:                 defaults.EnableCORS,
		CORSOrigin:                 defaults.CORSOrigin,
		ResponseHeaderTimeout:      defaults.ResponseHeaderTimeout,
		HighReasoningHeaderTimeout: defaults.HighReasoningHeaderTimeout,
		StreamIdleTimeout:          defaults.StreamIdleTimeout,
		StreamContentIdleTimeout:   defaults.StreamContentIdleTimeout,

		// 指标稳态常量：窗口与失败率阈值都按“上游本来就不稳”放宽，
		// 避免偶发抖动就把整个 Key 判死。
		MetricsWindowSize:       20,
		MetricsFailureThreshold: 0.7,

		MetricsRetentionDays: defaults.MetricsRetentionDays,
	}
}

// LoadEnvConfig 只在启动时读取环境变量。缺失采用默认值，显式无效值必须报错。
func LoadEnvConfig() (*EnvConfig, error) {
	current := DefaultEnvConfig()
	if value, exists := os.LookupEnv("PORT"); exists {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("PORT 必须是 1 至 65535 之间的整数")
		}
		current.Port = port
	}
	for key, target := range map[string]*bool{"ENABLE_WEB_UI": &current.EnableWebUI, "LOG_TO_CONSOLE": &current.LogToConsole} {
		if value, exists := os.LookupEnv(key); exists {
			if value != "true" && value != "false" {
				return nil, fmt.Errorf("%s 必须是 true 或 false", key)
			}
			*target = value == "true"
		}
	}
	if value, exists := os.LookupEnv("ENV"); exists {
		if value != "production" && value != "development" {
			return nil, fmt.Errorf("ENV 必须是 production 或 development")
		}
		current.Env = value
	}
	if value, exists := os.LookupEnv("LOG_LEVEL"); exists {
		switch value {
		case "error", "warn", "info", "debug":
			current.LogLevel = value
		default:
			return nil, fmt.Errorf("LOG_LEVEL 必须是 error、warn、info 或 debug")
		}
	}
	if value, exists := os.LookupEnv("LOG_FORMAT"); exists {
		if value != "text" && value != "json" {
			return nil, fmt.Errorf("LOG_FORMAT 必须是 text 或 json")
		}
		current.LogFormat = value
	}
	current.ProxyAccessKey = os.Getenv("PROXY_ACCESS_KEY")
	if strings.ContainsAny(current.ProxyAccessKey, "\r\n") || (current.ProxyAccessKey != "" && strings.TrimSpace(current.ProxyAccessKey) == "") {
		return nil, fmt.Errorf("PROXY_ACCESS_KEY 不能只含空白或换行")
	}
	if current.IsProduction() && isPublicExampleCredential(current.ProxyAccessKey) {
		return nil, fmt.Errorf("生产模式必须显式设置 PROXY_ACCESS_KEY，不能使用公开示例值")
	}
	current.ProxyLoginKey = os.Getenv("PROXY_LOGIN_KEY")
	if strings.ContainsAny(current.ProxyLoginKey, "\r\n") || (current.ProxyLoginKey != "" && strings.TrimSpace(current.ProxyLoginKey) == "") {
		return nil, fmt.Errorf("PROXY_LOGIN_KEY 不能只含空白或换行")
	}
	if current.IsProduction() && isPublicExampleCredential(current.ProxyLoginKey) {
		return nil, fmt.Errorf("PROXY_LOGIN_KEY 不能使用公开示例值")
	}
	paths, err := candidateDotEnvPaths()
	if err != nil {
		return nil, err
	}
	current.loginKeyState.path, err = loginDotEnvPath(paths)
	if err != nil {
		return nil, err
	}
	current.QuietPollingLogs = current.LogLevel != "debug"
	return current, nil
}

func isPublicExampleCredential(value string) bool {
	switch strings.TrimSpace(value) {
	case "your-proxy-access-key", "your-super-strong-secret-key", "your-secure-access-key-here", "your-secure-key", "your-separate-console-password":
		return true
	default:
		return false
	}
}

// ListenAddress 将显式开发模式限制在本机；生产模式监听所有网络接口。
func (c *EnvConfig) ListenAddress() string {
	if c.IsDevelopment() {
		return fmt.Sprintf("127.0.0.1:%d", c.Port)
	}
	return fmt.Sprintf(":%d", c.Port)
}

// IsDevelopment 是否为开发环境
func (c *EnvConfig) IsDevelopment() bool {
	return c.Env == "development"
}

// IsProduction 是否为生产环境
func (c *EnvConfig) IsProduction() bool {
	return c.Env == "production"
}

// DefaultDotEnvContent 是无配置文件时创建的最小启动配置。
const DefaultDotEnvContent = "PROXY_ACCESS_KEY=\r\nPROXY_LOGIN_KEY=\r\nPORT=3000\r\nENV=production\r\nENABLE_WEB_UI=true\r\nLOG_TO_CONSOLE=false\r\n"

// LoadDotEnv 保留进程环境优先级，无文件时在工作目录排他创建默认配置。
func LoadDotEnv() ([]string, error) {
	paths, err := candidateDotEnvPaths()
	if err != nil {
		return nil, err
	}
	return loadDotEnvPaths(paths)
}

func loadDotEnvPaths(paths []string) ([]string, error) {
	loaded := make([]string, 0, len(paths))
	for _, envPath := range paths {
		if _, err := os.Stat(envPath); err != nil {
			if !os.IsNotExist(err) {
				return loaded, fmt.Errorf("无法访问 %s: %w", envPath, err)
			}
			continue
		}
		if err := godotenv.Load(envPath); err != nil {
			return loaded, fmt.Errorf("加载 %s 失败: %w", envPath, err)
		}
		loaded = append(loaded, envPath)
	}
	if len(loaded) != 0 {
		return loaded, nil
	}
	path := paths[len(paths)-1]
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, writeErr := file.WriteString(DefaultDotEnvContent)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr != nil {
			return nil, fmt.Errorf("创建 %s 失败: %w", path, writeErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("关闭 %s 失败: %w", path, closeErr)
		}
	} else if !os.IsExist(err) {
		return nil, fmt.Errorf("创建 %s 失败: %w", path, err)
	}
	if err := godotenv.Load(path); err != nil {
		return nil, fmt.Errorf("加载 %s 失败: %w", path, err)
	}
	return append(loaded, path), nil
}

func candidateDotEnvPaths() ([]string, error) {
	paths := make([]string, 0, 2)
	executablePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("解析可执行文件路径失败: %w", err)
	}
	workingPath, err := filepath.Abs(".env")
	if err != nil {
		return nil, fmt.Errorf("解析工作目录环境文件路径失败: %w", err)
	}
	executableEnv := filepath.Join(filepath.Dir(executablePath), ".env")
	paths = append(paths, executableEnv)
	if !SamePath(executableEnv, workingPath) {
		paths = append(paths, workingPath)
	}
	return paths, nil
}

// ShouldLog 是否应该记录日志
func (c *EnvConfig) ShouldLog(level string) bool {
	levels := map[string]int{
		"error": 0,
		"warn":  1,
		"info":  2,
		"debug": 3,
	}

	currentLevel, ok := levels[c.LogLevel]
	if !ok {
		currentLevel = 2 // 默认 info
	}

	requestLevel, ok := levels[level]
	if !ok {
		return false
	}

	return requestLevel <= currentLevel
}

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
