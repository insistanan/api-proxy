// 运行 testExample/scratch/go 下的临时 Go 测试，不把文件放进 backend-go。
// 目录镜像 backend-go 的包路径，例如 testExample/scratch/go/internal/proxycore/foo_test.go
// 会通过 go test -overlay 作为 internal/proxycore 包内的测试编译，可访问未导出标识符。
// 用法：node scripts/scratch-go-test.mjs [包相对路径前缀...] [-- go test 参数...]
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import process from "node:process";

const repoRoot = path.resolve(import.meta.dirname, "..");
const scratchRoot = path.join(repoRoot, "testExample", "scratch", "go");
const backendRoot = path.join(repoRoot, "backend-go");

const argv = process.argv.slice(2);
const sep = argv.indexOf("--");
const filters = (sep === -1 ? argv : argv.slice(0, sep)).map((f) => f.replaceAll("\\", "/").replace(/^\.\//, "").replace(/\/+$/, ""));
const goArgs = sep === -1 ? [] : argv.slice(sep + 1);

function collect(dir) {
  if (!fs.existsSync(dir)) return [];
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) return collect(full);
    return entry.name.endsWith("_test.go") ? [full] : [];
  });
}

const replace = {};
const packages = new Set();
for (const file of collect(scratchRoot)) {
  const relDir = path.relative(scratchRoot, path.dirname(file)).split(path.sep).join("/");
  if (filters.length && !filters.some((f) => relDir === f || relDir.startsWith(f + "/"))) continue;
  const targetDir = path.join(backendRoot, relDir);
  if (!fs.existsSync(targetDir)) {
    console.error(`[scratch] ${path.relative(repoRoot, file)} 对应的包目录 backend-go/${relDir} 不存在`);
    process.exit(1);
  }
  const virtual = path.join(targetDir, "zz_scratch_" + path.basename(file));
  if (fs.existsSync(virtual)) {
    console.error(`[scratch] ${path.relative(repoRoot, virtual)} 已真实存在，拒绝覆盖`);
    process.exit(1);
  }
  replace[virtual] = file;
  packages.add("./" + (relDir || "."));
}

if (!packages.size) {
  console.error("[scratch] testExample/scratch/go 下没有匹配的 *_test.go");
  process.exit(1);
}

const overlay = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "scratch-go-")), "overlay.json");
fs.writeFileSync(overlay, JSON.stringify({ Replace: replace }));
try {
  const args = ["test", "-count=1", "-overlay", overlay, ...goArgs, ...packages];
  console.log(`[scratch] go ${args.join(" ")}`);
  const result = spawnSync("go", args, { cwd: backendRoot, stdio: "inherit" });
  if (result.error) throw result.error;
  process.exitCode = result.status ?? 1;
} finally {
  fs.rmSync(path.dirname(overlay), { recursive: true, force: true });
}
