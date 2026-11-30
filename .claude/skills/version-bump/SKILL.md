---
name: version-bump
description: 升级项目版本（patch、minor、major 或指定版本）。仅咨询版本或提交代码时不触发；提交、打 tag 和推送按用户授权执行。
version: 1.1.0
author: https://github.com/insistanan/api-proxy/
allowed-tools: Bash, Read, Write
context: fork
---

# 版本升级

1. 检查工作区和暂存区，读根 `VERSION` 和 `CHANGELOG.md`，确定授权范围。`VERSION` 格式为 `v{major}.{minor}.{patch}`，不带后缀。默认升 patch；升 minor 将 patch 归零，升 major 将 minor、patch 归零。仅要求给当前版本打 tag 时跳过修改版本。
2. 改 `VERSION`，同步 `frontend/package.json` 中无 `v` 的版本及锁文件已有的根包版本，不改依赖版本。把 `CHANGELOG.md` 的 `[Unreleased]` 归入新版本，用当前日期、不编造条目。文档需写当前版本时引用 `VERSION`；核对目录与协议说明。看 diff 确认版本一致，保留用户改动及暂存状态。
3. 获授权提交时，先确认待提交内容已通过根目录 `npm run check` 或 `make check`。运行门禁也须获授权；未运行或失败就说明原因，不提交。只暂存和提交获授权的文件或片段，可用 `chore: bump version to v{版本}`。
4. 按授权打 tag 和推送。`--no-tag` 或用户要求不打 tag 时跳过。推送目标从当前分支和远程配置确定。汇报新旧版本、改动、检查状态和实际完成的 Git 操作。

升版本本身不授权提交、打 tag 或推送。推送 `v*` tag 生成 Linux、macOS、Windows 的 amd64/arm64 发布草稿产物，不自动发布容器镜像。公告和公开发布交给 `github-release`；构建链路见[开发说明](../../../docs/开发说明.md#产物与发布)。
