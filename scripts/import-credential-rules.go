//go:build ignore

// 开发期凭据规则筛选与转换工具（不进入运行时二进制）。
// 从固定版本的 Gitleaks 规则配置筛选高置信度、可由本地 Go RE2 + keywords + entropy + allowlist 完整表达的
// 独立厂商密钥规则，输出为 backend-go/internal/safety/sensitive/rules/credentials.toml。
// 任何包含无法表达条件（如 path、复杂 allowlist、未知字段）的规则都会显式报错或记录在跳过清单中，绝不静默丢弃条件。
//
// 用法（在 backend-go 目录下执行）：
//   go run ../scripts/import-credential-rules.go -in <gitleaks.toml> -out internal/safety/sensitive/rules/credentials.toml -report internal/safety/sensitive/rules/SOURCES.md -version v8.28.0
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type upstreamConfig struct {
	Title      string         `toml:"title"`
	MinVersion string         `toml:"minVersion"`
	Allowlist  map[string]any `toml:"allowlist"`
	Rules      []upstreamRule `toml:"rules"`
}

type upstreamAllowlist struct {
	Description string   `toml:"description"`
	Condition   string   `toml:"condition"`
	RegexTarget string   `toml:"regexTarget"`
	Regexes     []string `toml:"regexes"`
	Paths       []string `toml:"paths"`
	Commits     []string `toml:"commits"`
	Stopwords   []string `toml:"stopwords"`
}

type upstreamRule struct {
	ID          string              `toml:"id"`
	Description string              `toml:"description"`
	Regex       string              `toml:"regex"`
	SecretGroup int                 `toml:"secretGroup"`
	Entropy     float64             `toml:"entropy"`
	Keywords    []string            `toml:"keywords"`
	Path        string              `toml:"path"`
	Tags        []string            `toml:"tags"`
	Allowlists  []upstreamAllowlist `toml:"allowlists"`
}

type outputRuleSet struct {
	Source  string       `toml:"source"`
	Version string       `toml:"version"`
	License string       `toml:"license"`
	Rules   []outputRule `toml:"rules"`
}

type outputRule struct {
	ID               string   `toml:"id"`
	Regex            string   `toml:"regex"`
	SecretGroup      int      `toml:"secret_group,omitempty"`
	Entropy          float64  `toml:"entropy,omitempty"`
	Keywords         []string `toml:"keywords"`
	AllowlistRegexes []string `toml:"allowlist_regexes,omitempty"`
}

type skippedRule struct {
	ID     string
	Reason string
}

// 明确排除的规则：或已被现有规则覆盖、或关键词过短/过泛在编程场景下易引发高频扫描或误报。
var excludedRuleReasons = map[string]string{
	// 已有内置规则专门处理（含更完整的上下文/格式/代码语境排除）
	"generic-api-key":         "由内置 named_secret / high_entropy 处理",
	"private-key":             "由内置 private_key 处理",
	"curl-auth-header":        "面向命令行扫描，由内置 api_key(Bearer) 与 named_secret 处理",
	"curl-auth-user":          "面向命令行扫描，由内置 connection_string 与 named_secret 处理",
	"jwt":                     "关键词 ey 过泛；由内置 knownAPIKeyPattern(eyJ) 处理",
	"jwt-base64":              "关键词 zxlk 过短；避免 Base64 文本误报",
	"openai-api-key":          "由内置 knownAPIKeyPattern(sk-) 更宽覆盖",
	"anthropic-api-key":       "由内置 knownAPIKeyPattern(sk-ant-) 更宽覆盖",
	"anthropic-admin-api-key": "由内置 knownAPIKeyPattern(sk-ant-) 更宽覆盖",
	"github-pat":              "由内置 knownAPIKeyPattern(ghp_) 更宽覆盖",
	"github-fine-grained-pat": "由内置 knownAPIKeyPattern(github_pat_) 更宽覆盖",
	"github-oauth":            "由内置 knownAPIKeyPattern(gho_) 更宽覆盖",
	"github-refresh-token":    "由内置 knownAPIKeyPattern(ghr_) 更宽覆盖",
	"github-app-token":        "由内置 knownAPIKeyPattern(ghu_/ghs_) 更宽覆盖",
	"gcp-api-key":             "由内置 knownAPIKeyPattern(AIza) 更宽覆盖",
	"aws-access-token":        "由内置 knownAPIKeyPattern(AKIA/ASIA) 覆盖，且含非敏感账号前缀",
	// 关键词过短/过泛，易在编程代码和普通日志中高频触发或误报
	"twilio-api-key":                     "关键词 sk 过短过泛",
	"octopus-deploy-api-key":             "关键词 api- 在代码与 URL 中极常见",
	"facebook-access-token":              "关键词 facebook 过泛且无独立固定前缀",
	"azure-ad-client-secret":             "关键词 q~ 仅 2 字节过短",
	"authress-service-client-access-key": "关键词 sc_/ext_ 偏短",
	"clickhouse-cloud-api-secret-key":    "关键词 4b1d 为 4 位 hex，易在哈希/UUID 中触发",
	"harness-api-key":                    "关键词 pat./sat. 在普通文本中常见",
	"airtable-personnal-access-token":    "关键词 airtable 过泛，正则不含 airtable 前缀",
	"gitlab-session-cookie":              "匹配 cookie 赋值形态而非独立凭据令牌",
	"sidekiq-sensitive-url":              "URL 凭据形态已由内置 connection_string 覆盖",
	"sourcegraph-access-token":           "正则含裸 40 位十六进制分支且关键词为 sourcegraph，易误报 git commit SHA",
}

func main() {
	inPath := flag.String("in", "", "上游 gitleaks.toml 路径")
	outPath := flag.String("out", "", "输出 credentials.toml 路径")
	reportPath := flag.String("report", "", "输出 SOURCES.md 路径")
	version := flag.String("version", "v8.28.0", "上游版本号")
	flag.Parse()

	if *inPath == "" || *outPath == "" {
		fmt.Fprintln(os.Stderr, "必须指定 -in 与 -out")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取上游文件失败: %v\n", err)
		os.Exit(1)
	}

	var cfg upstreamConfig
	dec := toml.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		fmt.Fprintf(os.Stderr, "上游 TOML 包含未知字段或格式错误（拒绝静默忽略）: %v\n", err)
		os.Exit(1)
	}

	var kept []outputRule
	var skipped []skippedRule

	for _, r := range cfg.Rules {
		if reason, ok := excludedRuleReasons[r.ID]; ok {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: reason})
			continue
		}
		if r.Path != "" {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: "依赖 path 文件路径过滤，无法在文本段中无损表达"})
			continue
		}
		if r.Regex == "" {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: "缺少 regex"})
			continue
		}
		if len(r.Keywords) == 0 {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: "缺少 keywords 预筛词"})
			continue
		}
		if isAssignmentContextRule(r.Regex) {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: "依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理"})
			continue
		}
		allowRegexes, allowReason := extractSimpleAllowlist(r.Allowlists)
		if allowReason != "" {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: allowReason})
			continue
		}
		if shortKw := findUnsafeKeyword(r.Keywords); shortKw != "" {
			skipped = append(skipped, skippedRule{ID: r.ID, Reason: fmt.Sprintf("关键词 %q 过短（<3 字节），不适合在线预筛", shortKw)})
			continue
		}

		// 验证正则在 Go RE2 下可编译且捕获组有效
		re, err := regexp.Compile(r.Regex)
		if err != nil {
			fmt.Fprintf(os.Stderr, "规则 %s 正则编译失败: %v\n", r.ID, err)
			os.Exit(1)
		}
		if r.SecretGroup < 0 || r.SecretGroup > re.NumSubexp() {
			fmt.Fprintf(os.Stderr, "规则 %s 的 secretGroup=%d 超出捕获组数量 %d\n", r.ID, r.SecretGroup, re.NumSubexp())
			os.Exit(1)
		}
		secretGroup := r.SecretGroup
		if secretGroup == 0 {
			switch re.NumSubexp() {
			case 0:
				secretGroup = 0
			case 1:
				secretGroup = 1
			default:
				if strings.HasSuffix(r.Regex, `(?:[\x60'"\s;]|\\[nr]|$)`) {
					// 如 heroku-api-key-v2 存在冗余外层括号，取最外层捕获组避免吞掉尾随分隔符。
					secretGroup = 1
				} else {
					secretGroup = 0
				}
			}
		}
		for _, ar := range allowRegexes {
			if _, err := regexp.Compile(ar); err != nil {
				fmt.Fprintf(os.Stderr, "规则 %s 的 allowlist 正则编译失败: %v\n", r.ID, err)
				os.Exit(1)
			}
		}

		keywords := make([]string, 0, len(r.Keywords))
		for _, kw := range r.Keywords {
			keywords = append(keywords, strings.ToLower(kw))
		}
		kept = append(kept, outputRule{
			ID:               r.ID,
			Regex:            r.Regex,
			SecretGroup:      secretGroup,
			Entropy:          r.Entropy,
			Keywords:         keywords,
			AllowlistRegexes: allowRegexes,
		})
	}

	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].ID < skipped[j].ID })

	out := outputRuleSet{
		Source:  "https://github.com/gitleaks/gitleaks",
		Version: *version,
		License: "MIT",
		Rules:   kept,
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# 由 scripts/import-credential-rules.go 自动生成，请勿手工修改。\n")
	fmt.Fprintf(&buf, "# 上游来源：Gitleaks %s (MIT License)\n", *version)
	fmt.Fprintf(&buf, "# 共审核 %d 条规则：导入 %d 条高置信度厂商独立前缀规则，跳过 %d 条（详见同目录 SOURCES.md）。\n\n", len(cfg.Rules), len(kept), len(skipped))
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "序列化输出 TOML 失败: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outPath, buf.Bytes(), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "写入 %s 失败: %v\n", *outPath, err)
		os.Exit(1)
	}

	if *reportPath != "" {
		var md bytes.Buffer
		fmt.Fprintf(&md, "# 外部凭据规则来源与筛选清单\n\n")
		fmt.Fprintf(&md, "- 上游项目：[Gitleaks](https://github.com/gitleaks/gitleaks)\n")
		fmt.Fprintf(&md, "- 固定版本：`%s`\n", *version)
		fmt.Fprintf(&md, "- 许可证：MIT（全文见同目录 `LICENSE-gitleaks.txt`）\n")
		fmt.Fprintf(&md, "- 选型说明：Betterleaks v1.10.1（MIT，466 条规则）有 419 条依赖其自定义 `filter` 表达式引擎，无法在文本网关中无损表达；因此采用 Gitleaks %s 的纯 RE2 + keywords + entropy 规则集。\n", *version)
		fmt.Fprintf(&md, "- 筛选结果：共审核 **%d** 条上游规则，导入 **%d** 条高置信度厂商独立前缀规则，显式跳过 **%d** 条。\n\n", len(cfg.Rules), len(kept), len(skipped))
		fmt.Fprintf(&md, "## 已导入规则（%d 条）\n\n", len(kept))
		fmt.Fprintf(&md, "| 规则 ID | 预筛关键词 | 熵阈值 |\n|---|---|---|\n")
		for _, r := range kept {
			ent := "—"
			if r.Entropy > 0 {
				ent = fmt.Sprintf("%.2g", r.Entropy)
			}
			fmt.Fprintf(&md, "| `%s` | `%s` | %s |\n", r.ID, strings.Join(r.Keywords, "`, `"), ent)
		}
		fmt.Fprintf(&md, "\n## 显式跳过清单（%d 条）\n\n", len(skipped))
		fmt.Fprintf(&md, "| 规则 ID | 跳过原因 |\n|---|---|\n")
		for _, s := range skipped {
			fmt.Fprintf(&md, "| `%s` | %s |\n", s.ID, s.Reason)
		}
		if err := os.WriteFile(*reportPath, md.Bytes(), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "写入 %s 失败: %v\n", *reportPath, err)
			os.Exit(1)
		}
	}

	fmt.Printf("完成：共审核 %d 条，导入 %d 条，跳过 %d 条\n", len(cfg.Rules), len(kept), len(skipped))
}

func isAssignmentContextRule(regex string) bool {
	return strings.Contains(regex, `(?:=|>|:{1,3}=`) ||
		strings.Contains(regex, `[\s'"]{0,3}(?:=|>`) ||
		strings.Contains(regex, `[\x60'"\s=]{0,5}(`) && strings.Contains(regex, `[\w.-]{0,50}?`)
}

func extractSimpleAllowlist(lists []upstreamAllowlist) ([]string, string) {
	if len(lists) == 0 {
		return nil, ""
	}
	var regexes []string
	for _, a := range lists {
		if len(a.Paths) > 0 || len(a.Commits) > 0 || len(a.Stopwords) > 0 {
			return nil, "包含 paths/commits/stopwords 复杂 allowlist，不静默丢弃条件"
		}
		if a.RegexTarget != "" && a.RegexTarget != "secret" {
			return nil, fmt.Sprintf("包含 regexTarget=%q 的 allowlist，无法仅在密钥值上无损表达", a.RegexTarget)
		}
		if a.Condition != "" && strings.ToUpper(a.Condition) != "OR" {
			return nil, fmt.Sprintf("包含 condition=%q 的 allowlist", a.Condition)
		}
		regexes = append(regexes, a.Regexes...)
	}
	return regexes, ""
}

func findUnsafeKeyword(keywords []string) string {
	for _, kw := range keywords {
		if len(kw) < 3 {
			return kw
		}
	}
	return ""
}
