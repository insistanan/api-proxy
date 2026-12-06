package converters

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/infra/conversion"
)

// ApplyChannelExtraParams 把渠道自定义参数写入最终上游请求体。
// 调用点必须在模型映射、协议转换、思考覆盖等所有改写之后，渠道值覆盖客户端同名字段。
// 参数名是上游协议自己的字段路径；无法写入时显式报错，不跳过。
func ApplyChannelExtraParams(body []byte, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if upstream == nil || len(upstream.ExtraParams) == 0 {
		return body, nil
	}
	params, err := conversion.ParseExtraParams(upstream.ExtraParams)
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, fmt.Errorf("渠道自定义参数需要有效的 JSON 请求对象")
	}
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := body
	for _, key := range keys {
		result, err = sjson.SetBytes(result, key, params[key])
		if err != nil {
			return nil, fmt.Errorf("写入渠道自定义参数 %s 失败: %w", key, err)
		}
	}
	log.Printf("[ExtraParams] 渠道 %s 已覆盖请求参数: %s", upstream.Name, strings.Join(keys, ", "))
	return result, nil
}
