# 外部凭据规则来源与筛选清单

- 上游项目：[Gitleaks](https://github.com/gitleaks/gitleaks)
- 固定版本：`v8.28.0`
- 许可证：MIT（全文见同目录 `LICENSE-gitleaks.txt`）
- 选型说明：Betterleaks v1.10.1（MIT，466 条规则）有 419 条依赖其自定义 `filter` 表达式引擎，无法在文本网关中无损表达；因此采用 Gitleaks v8.28.0 的纯 RE2 + keywords + entropy 规则集。
- 筛选结果：共审核 **217** 条上游规则，导入 **88** 条高置信度厂商独立前缀规则，显式跳过 **129** 条。

## 已导入规则（88 条）

| 规则 ID | 预筛关键词 | 熵阈值 |
|---|---|---|
| `1password-secret-key` | `a3-` | 3.8 |
| `1password-service-account-token` | `ops_` | 4 |
| `adobe-client-secret` | `p8e-` | 2 |
| `age-secret-key` | `age-secret-key-1` | — |
| `alibaba-access-key-id` | `ltai` | 2 |
| `artifactory-api-key` | `akcp` | 4.5 |
| `artifactory-reference-token` | `cmvmd` | 4.5 |
| `clojars-api-token` | `clojars_` | 2 |
| `cloudflare-origin-ca-key` | `cloudflare`, `v1.0-` | 2 |
| `databricks-api-token` | `dapi` | 3 |
| `digitalocean-access-token` | `doo_v1_` | 3 |
| `digitalocean-pat` | `dop_v1_` | 3 |
| `digitalocean-refresh-token` | `dor_v1_` | — |
| `doppler-api-token` | `dp.pt.` | 2 |
| `duffel-api-token` | `duffel_` | 2 |
| `dynatrace-api-token` | `dt0c01.` | 4 |
| `easypost-api-token` | `ezak` | 2 |
| `easypost-test-api-token` | `eztk` | 2 |
| `facebook-page-access-token` | `eaam`, `eaac` | 4 |
| `flutterwave-encryption-key` | `flwseck_test` | 2 |
| `flutterwave-public-key` | `flwpubk_test` | 2 |
| `flutterwave-secret-key` | `flwseck_test` | 2 |
| `flyio-access-token` | `fo1_`, `fm1`, `fm2_` | 4 |
| `frameio-api-token` | `fio-u-` | — |
| `gitlab-cicd-job-token` | `glcbt-` | 3 |
| `gitlab-deploy-token` | `gldt-` | 3 |
| `gitlab-feature-flag-client-token` | `glffct-` | 3 |
| `gitlab-feed-token` | `glft-` | 3 |
| `gitlab-incoming-mail-token` | `glimt-` | 3 |
| `gitlab-kubernetes-agent-token` | `glagent-` | 3 |
| `gitlab-oauth-app-secret` | `gloas-` | 3 |
| `gitlab-pat` | `glpat-` | 3 |
| `gitlab-pat-routable` | `glpat-` | 4 |
| `gitlab-ptt` | `glptt-` | 3 |
| `gitlab-rrt` | `gr1348941` | 3 |
| `gitlab-runner-authentication-token` | `glrt-` | 3 |
| `gitlab-runner-authentication-token-routable` | `glrt-` | 4 |
| `gitlab-scim-token` | `glsoat-` | 3 |
| `grafana-api-key` | `eyjrijoi` | 3 |
| `grafana-cloud-api-token` | `glc_` | 3 |
| `grafana-service-account-token` | `glsa_` | 3 |
| `hashicorp-tf-api-token` | `atlasv1` | 3.5 |
| `heroku-api-key-v2` | `hrku-aa` | 4 |
| `huggingface-access-token` | `hf_` | 2 |
| `huggingface-organization-api-token` | `api_org_` | 2 |
| `infracost-api-token` | `ico-` | 3 |
| `intra42-client-secret` | `intra`, `s-s4t2ud-`, `s-s4t2af-` | 3 |
| `linear-api-key` | `lin_api_` | 2 |
| `maxmind-license-key` | `_mmk` | 4 |
| `microsoft-teams-webhook` | `webhook.office.com`, `webhookb2`, `incomingwebhook` | — |
| `notion-api-token` | `ntn_` | 4 |
| `npm-access-token` | `npm_` | 2 |
| `openshift-user-token` | `sha256~` | 3.5 |
| `perplexity-api-key` | `pplx-` | 4 |
| `planetscale-api-token` | `pscale_tkn_` | 3 |
| `planetscale-oauth-token` | `pscale_oauth_` | 3 |
| `planetscale-password` | `pscale_pw_` | 3 |
| `postman-api-token` | `pmak-` | 3 |
| `prefect-api-token` | `pnu_` | 2 |
| `pulumi-api-token` | `pul-` | 2 |
| `pypi-upload-token` | `pypi-ageichlwas5vcmc` | 3 |
| `readme-api-token` | `rdme_` | 2 |
| `rubygems-api-token` | `rubygems_` | 2 |
| `scalingo-api-token` | `tk-us-` | 2 |
| `sendgrid-api-token` | `sg.` | 2 |
| `sendinblue-api-token` | `xkeysib-` | 2 |
| `sentry-org-token` | `sntrys_eyjpyxqio` | 4.5 |
| `sentry-user-token` | `sntryu_` | 3.5 |
| `settlemint-application-access-token` | `sm_aat` | 3 |
| `settlemint-personal-access-token` | `sm_pat` | 3 |
| `settlemint-service-access-token` | `sm_sat` | 3 |
| `shippo-api-token` | `shippo_` | 2 |
| `shopify-access-token` | `shpat_` | 2 |
| `shopify-custom-access-token` | `shpca_` | 2 |
| `shopify-private-app-access-token` | `shppa_` | 2 |
| `shopify-shared-secret` | `shpss_` | 2 |
| `slack-app-token` | `xapp` | 2 |
| `slack-bot-token` | `xoxb` | 3 |
| `slack-config-access-token` | `xoxe.xoxb-`, `xoxe.xoxp-` | 2 |
| `slack-config-refresh-token` | `xoxe-` | 2 |
| `slack-legacy-bot-token` | `xoxb` | 2 |
| `slack-legacy-token` | `xoxo`, `xoxs` | 2 |
| `slack-legacy-workspace-token` | `xoxa`, `xoxr` | 2 |
| `slack-user-token` | `xoxp-`, `xoxe-` | 2 |
| `slack-webhook-url` | `hooks.slack.com` | — |
| `square-access-token` | `sq0atp-`, `eaaa` | 2 |
| `stripe-access-token` | `sk_test`, `sk_live`, `sk_prod`, `rk_test`, `rk_live`, `rk_prod` | 2 |
| `vault-batch-token` | `hvb.` | 4 |

## 显式跳过清单（129 条）

| 规则 ID | 跳过原因 |
|---|---|
| `adafruit-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `adobe-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `airtable-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `algolia-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `alibaba-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `anthropic-admin-api-key` | 由内置 knownAPIKeyPattern(sk-ant-) 更宽覆盖 |
| `anthropic-api-key` | 由内置 knownAPIKeyPattern(sk-ant-) 更宽覆盖 |
| `asana-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `asana-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `atlassian-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `authress-service-client-access-key` | 关键词 sc_/ext_ 偏短 |
| `aws-access-token` | 由内置 knownAPIKeyPattern(AKIA/ASIA) 覆盖，且含非敏感账号前缀 |
| `azure-ad-client-secret` | 关键词 q~ 仅 2 字节过短 |
| `beamer-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `bitbucket-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `bitbucket-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `bittrex-access-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `bittrex-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `cisco-meraki-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `clickhouse-cloud-api-secret-key` | 关键词 4b1d 为 4 位 hex，易在哈希/UUID 中触发 |
| `cloudflare-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `cloudflare-global-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `codecov-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `cohere-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `coinbase-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `confluent-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `confluent-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `contentful-delivery-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `curl-auth-header` | 面向命令行扫描，由内置 api_key(Bearer) 与 named_secret 处理 |
| `curl-auth-user` | 面向命令行扫描，由内置 connection_string 与 named_secret 处理 |
| `datadog-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `defined-networking-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `discord-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `discord-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `discord-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `droneci-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `dropbox-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `dropbox-long-lived-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `dropbox-short-lived-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `etsy-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `facebook-access-token` | 关键词 facebook 过泛且无独立固定前缀 |
| `facebook-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `fastly-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `finicity-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `finicity-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `finnhub-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `flickr-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `freemius-secret-key` | 依赖 path 文件路径过滤，无法在文本段中无损表达 |
| `freshbooks-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `gcp-api-key` | 由内置 knownAPIKeyPattern(AIza) 更宽覆盖 |
| `generic-api-key` | 由内置 named_secret / high_entropy 处理 |
| `github-app-token` | 由内置 knownAPIKeyPattern(ghu_/ghs_) 更宽覆盖 |
| `github-fine-grained-pat` | 由内置 knownAPIKeyPattern(github_pat_) 更宽覆盖 |
| `github-oauth` | 由内置 knownAPIKeyPattern(gho_) 更宽覆盖 |
| `github-pat` | 由内置 knownAPIKeyPattern(ghp_) 更宽覆盖 |
| `github-refresh-token` | 由内置 knownAPIKeyPattern(ghr_) 更宽覆盖 |
| `gitlab-session-cookie` | 匹配 cookie 赋值形态而非独立凭据令牌 |
| `gitter-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `gocardless-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `harness-api-key` | 关键词 pat./sat. 在普通文本中常见 |
| `hashicorp-tf-password` | 依赖 path 文件路径过滤，无法在文本段中无损表达 |
| `heroku-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `hubspot-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `intercom-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `jfrog-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `jfrog-identity-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `jwt` | 关键词 ey 过泛；由内置 knownAPIKeyPattern(eyJ) 处理 |
| `jwt-base64` | 关键词 zxlk 过短；避免 Base64 文本误报 |
| `kraken-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `kubernetes-secret-yaml` | 依赖 path 文件路径过滤，无法在文本段中无损表达 |
| `kucoin-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `kucoin-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `launchdarkly-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `linear-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `linkedin-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `linkedin-client-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `lob-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `lob-pub-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mailchimp-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mailgun-private-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mailgun-pub-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mailgun-signing-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mapbox-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `mattermost-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `messagebird-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `messagebird-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `netlify-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `new-relic-browser-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `new-relic-insert-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `new-relic-user-api-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `new-relic-user-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `nuget-config-password` | 依赖 path 文件路径过滤，无法在文本段中无损表达 |
| `nytimes-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `octopus-deploy-api-key` | 关键词 api- 在代码与 URL 中极常见 |
| `okta-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `openai-api-key` | 由内置 knownAPIKeyPattern(sk-) 更宽覆盖 |
| `pkcs12-file` | 依赖 path 文件路径过滤，无法在文本段中无损表达 |
| `plaid-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `plaid-client-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `plaid-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `private-key` | 由内置 private_key 处理 |
| `privateai-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `rapidapi-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sendbird-access-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sendbird-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sentry-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sidekiq-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sidekiq-sensitive-url` | URL 凭据形态已由内置 connection_string 覆盖 |
| `snyk-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sonar-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sourcegraph-access-token` | 正则含裸 40 位十六进制分支且关键词为 sourcegraph，易误报 git commit SHA |
| `squarespace-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sumologic-access-id` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `sumologic-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `telegram-bot-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `travisci-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twilio-api-key` | 关键词 sk 过短过泛 |
| `twitch-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twitter-access-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twitter-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twitter-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twitter-api-secret` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `twitter-bearer-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `typeform-api-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `vault-service-token` | 关键词 "s." 过短（<3 字节），不适合在线预筛 |
| `yandex-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `yandex-api-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `yandex-aws-access-token` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
| `zendesk-secret-key` | 依赖通用键值赋值上下文，由内置 named_secret / high_entropy 处理 |
