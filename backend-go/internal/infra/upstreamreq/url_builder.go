package upstreamreq

import "strings"

func hasVersionSuffix(baseURL string) bool {
	slash := strings.LastIndexByte(baseURL, '/')
	version, ok := strings.CutPrefix(baseURL[slash+1:], "v")
	rest := strings.TrimLeft(version, "0123456789")
	return slash >= 0 && ok && len(rest) < len(version) && strings.TrimLeft(rest, "abcdefghijklmnopqrstuvwxyz") == ""
}

// BuildUpstreamURL 按上游渠道地址约定拼接完整 URL，是"#"后缀与版本前缀
// 规则的唯一出处：
//
//  1. baseURL 以 "#" 结尾 → 剥离 "#"，跳过自动版本前缀（地址视为完整）；
//  2. 剥离末尾 "/"；
//  3. baseURL 已含版本号段（如 /v1、/v2、/v1beta）→ 直接拼接 endpoint；
//  4. 否则在 endpoint 前插入 defaultVersionPrefix（如 "/v1"、"/v1beta"）。
//
// endpoint 会被规整为以单个 "/" 开头。useFullURL 为 true 时直接使用
// baseURL，不规整路径、不追加版本号、接口路径或流式查询参数。
func BuildUpstreamURL(baseURL, defaultVersionPrefix, endpoint string, useFullURL ...bool) string {
	if len(useFullURL) > 0 && useFullURL[0] {
		return baseURL
	}
	skipVersionPrefix := strings.HasSuffix(baseURL, "#")
	if skipVersionPrefix {
		baseURL = strings.TrimSuffix(baseURL, "#")
	}
	baseURL = strings.TrimSuffix(baseURL, "/")

	endpoint = "/" + strings.TrimLeft(endpoint, "/")

	if skipVersionPrefix || hasVersionSuffix(baseURL) {
		return baseURL + endpoint
	}
	return baseURL + defaultVersionPrefix + endpoint
}
