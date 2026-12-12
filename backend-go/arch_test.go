package apiproxy

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const internalModulePrefix = "insistanan/api-proxy/internal/"

type archLayer int

const (
	layerL0 archLayer = iota // 零业务依赖原语层
	layerL1                  // 基础设施层
	layerL2                  // 核心域能力层（storage / dialogue / orchestration / protocol）
	layerL3                  // 编排与垂直业务域（proxycore / safety / management / clients）
	layerL4                  // HTTP 接入与 Gin 中间件层（api / infra/middleware）
)

func (l archLayer) String() string {
	switch l {
	case layerL0:
		return "L0"
	case layerL1:
		return "L1"
	case layerL2:
		return "L2"
	case layerL3:
		return "L3"
	case layerL4:
		return "L4"
	default:
		return "UNKNOWN"
	}
}

func classifyLayer(pkg string) archLayer {
	switch pkg {
	case "storage/atomicfile",
		"storage/sqlitedb",
		"infra/utils",
		"protocol/types",
		"protocol/codec",
		"protocol/schema",
		"protocol/items",
		"protocol/tokenusage",
		"protocol/visionmedia",
		"protocol/contract",
		"protocol/sse",
		"protocol/prompt":
		return layerL0
	case "infra/middleware":
		return layerL4
	}
	switch {
	case strings.HasPrefix(pkg, "infra/"):
		return layerL1
	case strings.HasPrefix(pkg, "protocol/"),
		strings.HasPrefix(pkg, "orchestration/"),
		strings.HasPrefix(pkg, "dialogue/"),
		strings.HasPrefix(pkg, "storage/"):
		return layerL2
	case pkg == "proxycore" || strings.HasPrefix(pkg, "proxycore/"),
		strings.HasPrefix(pkg, "safety/"),
		strings.HasPrefix(pkg, "management/"),
		strings.HasPrefix(pkg, "insights/"),
		pkg == "insights",
		pkg == "clients" || strings.HasPrefix(pkg, "clients/"):
		return layerL3
	case strings.HasPrefix(pkg, "api/"):
		return layerL4
	default:
		return archLayer(-1)
	}
}

func isCoreProxyDomain(pkg string) bool {
	if classifyLayer(pkg) == layerL0 {
		return false
	}
	return pkg == "proxycore" || strings.HasPrefix(pkg, "proxycore/") ||
		strings.HasPrefix(pkg, "protocol/") ||
		strings.HasPrefix(pkg, "orchestration/") ||
		strings.HasPrefix(pkg, "dialogue/") ||
		strings.HasPrefix(pkg, "safety/")
}

func peripheralGroup(pkg string) string {
	switch {
	case pkg == "clients" || strings.HasPrefix(pkg, "clients/"):
		return "clients"
	case pkg == "management/forest" || strings.HasPrefix(pkg, "management/forest/"):
		return "forest"
	case pkg == "management/modelsuggestions" || strings.HasPrefix(pkg, "management/modelsuggestions/"):
		return "modelsuggestions"
	case pkg == "insights" || strings.HasPrefix(pkg, "insights/"):
		return "insights"
	case pkg == "management/promptlibrary" || strings.HasPrefix(pkg, "management/promptlibrary/"):
		return "promptlibrary"
	case pkg == "management/memo" || strings.HasPrefix(pkg, "management/memo/"):
		return "memo"
	case pkg == "management/aisearch" || strings.HasPrefix(pkg, "management/aisearch/"):
		return "aisearch"
	default:
		return ""
	}
}

func topDomain(pkg string) string {
	if i := strings.IndexByte(pkg, '/'); i >= 0 {
		return pkg[:i]
	}
	return pkg
}

// knownArchViolations 登记重构过渡期的存量架构违规基线。
// 铁律：只减不增！新增违规或残留已修复的过期条目均会导致测试失败。
var knownArchViolations = map[string]struct{}{}

// TestArchitectureBoundaries 使用 Go AST 扫描全仓 internal/ 源码，强制约束：
// 1. L0 -> L4 单向无环分层依赖；
// 2. 非 L4 接入层禁止导入 gin；
// 3. SQLite 驱动仅限 storage/* 与 clients/history；
// 4. 核心代理域与外围生态域零交叉依赖，外围生态域之间零交叉依赖；
// 5. L2 / L3 子域隔离与无环方向；
// 6. 存量基线只减不增（已消除的旧条目必须同步移除）。
func TestArchitectureBoundaries(t *testing.T) {
	found := make(map[string]struct{})
	fset := token.NewFileSet()

	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		relFile := filepath.ToSlash(strings.TrimPrefix(path, "internal"+string(filepath.Separator)))
		fromPkg := filepath.ToSlash(filepath.Dir(relFile))
		fromLayer := classifyLayer(fromPkg)
		if fromLayer < 0 {
			t.Errorf("未分类的 internal 包，请更新 arch_test.go 的层级映射: %s (%s)", fromPkg, relFile)
			return nil
		}

		parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		require.NoError(t, parseErr, "解析 %s 失败: %v", path, parseErr)

		for _, imp := range parsed.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)

			// 规则 1：gin 仅限 L4（internal/api 与 internal/infra/middleware）
			if impPath == "github.com/gin-gonic/gin" {
				if fromLayer != layerL4 {
					found["GIN|"+relFile+"|"+impPath] = struct{}{}
				}
				continue
			}

			// 规则 2：SQLite 驱动仅限 storage/* 与 clients/history
			if impPath == "modernc.org/sqlite" {
				if !strings.HasPrefix(fromPkg, "storage/") && fromPkg != "clients/history" {
					found["SQLITE_DRIVER|"+relFile+"|"+impPath] = struct{}{}
				}
				continue
			}

			if !strings.HasPrefix(impPath, internalModulePrefix) {
				continue
			}
			toPkg := strings.TrimPrefix(impPath, internalModulePrefix)
			// 协议构建器只接收转换选项，禁止重新导入完整渠道配置。
			if strings.HasPrefix(fromPkg, "protocol/") && toPkg == "infra/config" {
				found["PROTOCOL_CONFIG|"+relFile+"|"+toPkg] = struct{}{}
			}
			toLayer := classifyLayer(toPkg)
			if toLayer < 0 {
				t.Errorf("未分类的目标包，请更新 arch_test.go 的层级映射: %s (被 %s 导入)", toPkg, relFile)
				continue
			}

			// 规则 3：严格单向分层，下层严禁依赖上层
			if fromLayer < toLayer {
				found["LAYER("+fromLayer.String()+"->"+toLayer.String()+")|"+relFile+"|"+toPkg] = struct{}{}
			}

			// 规则 4：核心代理域与外围生态域双向零交叉，外围生态域之间零交叉
			fromPeripheral := peripheralGroup(fromPkg)
			toPeripheral := peripheralGroup(toPkg)
			if isCoreProxyDomain(fromPkg) && toPeripheral != "" {
				found["CORE_PERIPHERAL|"+relFile+"|"+toPkg] = struct{}{}
			}
			if fromPeripheral != "" && isCoreProxyDomain(toPkg) {
				found["PERIPHERAL_CORE|"+relFile+"|"+toPkg] = struct{}{}
			}
			if fromPeripheral != "" && toPeripheral != "" && fromPeripheral != toPeripheral {
				found["PERIPHERAL_CROSS|"+relFile+"|"+toPkg] = struct{}{}
			}

			// 规则 5：L2 子域方向（storage 最低；dialogue 不依赖 orchestration/protocol；protocol 纯转换不依赖三者）
			if fromLayer == layerL2 && toLayer == layerL2 {
				fromTop, toTop := topDomain(fromPkg), topDomain(toPkg)
				if fromTop != toTop {
					switch fromTop {
					case "storage":
						found["L2_BOUNDARY("+fromTop+"->"+toTop+")|"+relFile+"|"+toPkg] = struct{}{}
					case "dialogue":
						if toTop == "orchestration" || toTop == "protocol" {
							found["L2_BOUNDARY("+fromTop+"->"+toTop+")|"+relFile+"|"+toPkg] = struct{}{}
						}
					case "protocol":
						found["L2_BOUNDARY("+fromTop+"->"+toTop+")|"+relFile+"|"+toPkg] = struct{}{}
					}
				}
			}

			// 规则 6：L3 垂直业务域隔离（仅允许 proxycore -> safety）
			if fromLayer == layerL3 && toLayer == layerL3 {
				fromTop, toTop := topDomain(fromPkg), topDomain(toPkg)
				if fromTop != toTop && (fromTop != "proxycore" || toTop != "safety") {
					// clients -> safety 已被 PERIPHERAL_CORE 捕获，避免重复登记
					if fromPeripheral == "" || !isCoreProxyDomain(toPkg) {
						found["L3_CROSS("+fromTop+"->"+toTop+")|"+relFile+"|"+toPkg] = struct{}{}
					}
				}
			}
		}
		return nil
	})
	require.NoError(t, err, "扫描 internal 目录失败: %v", err)

	var unexpected []string
	for v := range found {
		if _, ok := knownArchViolations[v]; !ok {
			unexpected = append(unexpected, v)
		}
	}
	sort.Strings(unexpected)
	for _, v := range unexpected {
		t.Errorf("新增架构边界违规（严禁加入白名单，请修复依赖方向）: %s", v)
	}

	var stale []string
	for v := range knownArchViolations {
		if _, ok := found[v]; !ok {
			stale = append(stale, v)
		}
	}
	sort.Strings(stale)
	for _, v := range stale {
		t.Errorf("架构白名单存在已修复的过期条目，请从 arch_test.go 中删除: %s", v)
	}
}
