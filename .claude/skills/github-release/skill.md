---
name: github-release
description: 从 CHANGELOG 整理 GitHub Release 公告，或按用户授权更新草稿、公开发布。不负责升级版本号。
version: 1.2.0
author: https://github.com/insistanan/api-proxy/
allowed-tools: Bash, Read
context: fork
---

# GitHub Release

1. 核对 Git 远程、目标 tag、Release 状态和 `gh` 登录权限；用户未指定版本时选最新版本，不按提交顺序猜。
2. 从目标版本上一个**公开版本**起，汇总 `CHANGELOG.md` 的改动，包括中间未公开版本。草稿不算起点。公告用中文写用户能感知的变化，合并重复项，省略文件路径、内部类型和实现细节。按「✨ 新功能」「🐛 修复」「🔧 改进」分组，空组不写。
3. 有比较起点时，末尾用 `---` 分隔并附 `**Full Changelog**: <仓库 URL>/compare/<上次公开 tag>...<目标 tag>`，仓库 URL 取实际远程。首次公开发布没有起点就说明，不编造 tag 或链接。只要公告正文时到此为止。
4. 写入前核对本轮[发布工作流](../../../.github/workflows/release.yml)汇总成功，以及目标 Release 的六个平台二进制、默认向量资源、清单、schema 和 `SHA256SUMS` 齐备。缺草稿先查构建和产物，不用空 Release 代替。公告通过临时文件用 `--notes-file` 传给 `gh release edit/create`；优先更新已有草稿，新建时显式用 `--draft`。只获授权更新草稿就保留草稿，明确授权公开发布后才用 `--draft=false`。
5. 操作后重新读取 Release 状态，汇报已核实的版本、链接、草稿或公开状态及实际清理项。失败时说明错误和已完成的操作。

多个草稿的改动可汇入同一公告。仅在用户要求清理并确认范围后删除旧草稿，保留对应 Git tag。
