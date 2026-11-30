# 议题跟踪：GitHub Issues

Issue 和规格统一放在 `insistanan/api-proxy` 的 GitHub Issues。使用 `gh`；首次写入前用 `gh repo view --json nameWithOwner` 核对仓库，写入命令显式指定 `--repo insistanan/api-proxy`。

## 常用操作

- 发布：`gh issue create --title "..." --body-file <file>`。
- 读取：`gh issue view <n> --json number,title,body,labels,comments`。
- 列表：`gh issue list --state open --json number,title,body,labels,comments`，按需加 `--label` 或调整 `--state`。
- 评论：`gh issue comment <n> --body-file <file>`。
- 标签：`gh issue edit <n> --add-label "..."` 或 `--remove-label "..."`。
- 关闭：先单独发评论说明原因，再用 `gh issue close <n>` 关闭。已关闭的议题只补评论。

## 子议题与阻塞关系

- 建立子议题：`gh api --method POST repos/insistanan/api-proxy/issues/<parent>/sub_issues -F sub_issue_id=<child-db-id>`。
- 添加阻塞项：`gh api --method POST repos/insistanan/api-proxy/issues/<child>/dependencies/blocked_by -F issue_id=<blocker-db-id>`。
- 上述参数中的数据库 ID 用 `gh api repos/insistanan/api-proxy/issues/<n> --jq .id` 获取，和 `#<n>` 不同。
- 用 `gh api repos/insistanan/api-proxy/issues/<n>/dependencies/blocked_by --paginate --jq '.[] | select(.state == "open") | .number'` 查开放的阻塞项。查询成功且没有输出时，议题才可开始。
- 确认仓库无法使用原生功能时，在子议题正文开头用 `Part of #<parent>` 和 `Blocked by: #<n>, #<n>` 记录关系，并在父议题维护任务列表。权限或网络错误应明确报告。

## Pull requests as a triage surface

**PRs as a request surface: no.**

如启用，使用 `gh pr view`、`gh pr diff`、`gh pr comment`、`gh pr edit` 和 `gh pr close` 处理外部 PR，共用分诊状态。GitHub 的 Issue 和 PR 共用编号；只收到编号时，先确认条目类型。

## Wayfinding operations

- 地图：使用带 `wayfinder:map` 标签的 Issue，正文维护 Notes、Decisions-so-far 和 Fog。
- 任务：关联为地图的子议题，按类型加 `wayfinder:research`、`wayfinder:prototype`、`wayfinder:grilling` 或 `wayfinder:task`。
- 选任务：用 `gh api --paginate repos/insistanan/api-proxy/issues/<map>/sub_issues` 读取子议题，按地图顺序取第一个开放、无人认领且没有开放阻塞项的议题。使用任务列表记录关系时，按列表顺序核对相同条件。
- 认领：首次写入用 `gh issue edit <n> --add-assignee @me`。
- 完成：评论记录结论，关闭议题，再把结论和链接补到地图的 Decisions-so-far。
