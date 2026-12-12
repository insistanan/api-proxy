# CLI 进阶参数、GIF 与下载配置

本文件承接低频参数、GIF 规则与网关下载排障，按需读取。

## 低频 CLI 参数

| 参数 | 说明 |
|---|---|
| `--model` | 覆盖 图片生成设置 中的默认模型。 |
| `--output-compression` | JPEG/WebP 压缩率 `0–100`；PNG/GIF/SVG 不支持。 |
| `--frame-count`、`--frame-duration-ms` | GIF 帧数（2–16）、单帧时长（≥20 ms，Responses 渠道 ≤2000），默认不发送。 |
| `--moderation` | 默认 `auto`；放宽审核用 `low`。 |
| `--input-fidelity` | 仅改图可用 `high` 或 `low`；默认不发送。 |
| `--download-proxy` | 覆盖 图片生成设置 的 `download_proxy`；传空字符串强制直连。 |

接口映射：无参考图走 `/v1/images/generations`；有参考图走 `/v1/images/edits`（`image[]`）。脚本不发 `response_format` 或 `stream`，单张不发 `n`；Responses 渠道由网关转换；多图不支持时不自动拆请求。

## GIF 规则

- 提示词须写清动作、先后顺序、镜头是否固定及首尾衔接方式（例如「抬手挥两次再回到起始姿势，镜头固定，首尾自然衔接」）。单写 `waving` 常得静态图；脚本不会把静态图转动画。
- 渠道跟随请求或配置未知时传 `--output-format gif`；渠道已固定 GIF 可省略格式。渠道非零帧数/时长会覆盖请求；固定静态格式或 SVG 会覆盖 GIF 请求。
- 显式传 `--output-format gif` 且未指定尺寸/档位/比例时，脚本默认 `512x512`。9 帧 × `1024x1024` 易超上游拼图预算导致报错或退回静态图，可据此建议改用 `512x512`。
- 一轮时长约 `帧数 × 毫秒 ÷ 1000` 秒；常用组合为 9 帧 × 200 ms（1.8 秒）或 12 帧 × 100 ms（1.2 秒）。`--n 2` 是生成两个文件，不是两帧。
- 示例：

```bash
node "<SKILL_DIR>/scripts/generate.mjs" --prompt "猫咪挥手两次后回到起始姿势，镜头固定，首尾自然衔接" --project "<项目根目录>" --name "挥手猫" --output-format gif --frame-count 9 --frame-duration-ms 200
```

## 配置与下载排障

- 脚本只读 `~/.api-proxy/official/generate-image.json` 的 `url`、`key`、`model` 与可选 `download_proxy`，不读环境变量。`key` 填网关的 `PROXY_ACCESS_KEY`。配置缺失时优先在网关设置 → 图片生成中保存连接。异机可按 `config.example.json` 补齐（示例模型需换成网关/上游支持的模型）。
- 严禁改写用户 图片生成设置，也不要在回复中暴露密钥、含认证信息的代理地址或临时签名 URL。
- `download_proxy` 仅用于下载 `data[].url`，不影响网关连接；HTTP(S) 代理需 Node.js ≥24.5.0，代理失败不切换直连。
- 脚本优先解码 `b64_json`，否则原样请求 `url`（保留 R2/S3 的 `X-Amz-*` 查询参数，不向存储发网关密钥，最多 5 次重定向，网关与下载各限 10 分钟）。
- HTTP 403 核对签名有效期与存储权限；代理、DNS、TLS、超时等按脚本返回的实际原因报告。
