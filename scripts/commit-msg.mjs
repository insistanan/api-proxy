// 校验提交信息首行：<type>(<scope>): 摘要。
// 只拦格式与类型，不判断摘要质量；merge、revert 与 rebase 的 fixup/squash 由 Git 生成，直接放行。
import fs from "node:fs";
import process from "node:process";

const types = "feat|fix|refactor|perf|test|docs|style|chore|ci|build|revert";
const header = new RegExp(`^(?:${types})(?:\\([a-z0-9][a-z0-9/-]*\\))?!?: \\S`);
// Git 在合并、还原和交互式变基时自己写首行，不对其套用上面的格式。
const generated = /^(?:Merge |Revert "|fixup! |squash! |amend! )/;

const file = process.argv[2];
if (!file) {
  console.error("[commit-msg] 缺少提交信息文件路径");
  process.exit(2);
}

const lines = fs.readFileSync(file, "utf8").replace(/\r\n/g, "\n").split("\n");
const subject = lines[0] ?? "";
const problems = [];

if (!generated.test(subject)) {
  if (!header.test(subject)) {
    problems.push("首行须为 `<类型>(<范围>): 摘要`，类型取 feat/fix/refactor/perf/test/docs/style/chore/ci/build/revert，范围小写可省略");
  }
  if (/[.。]$/.test(subject)) problems.push("摘要结尾不要加句号");
  if (subject !== subject.trimEnd()) problems.push("首行结尾不要留空格");
  if (lines.length > 1 && lines[1] !== "") problems.push("首行与正文之间留一个空行");
}

if (problems.length) {
  console.error(`[commit-msg] 提交信息不符合规范：${subject}`);
  for (const problem of problems) console.error(`  - ${problem}`);
  console.error("  例如：fix(logs): 请求详情按压缩方式显示中文名");
  process.exit(1);
}
