package clients

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"insistanan/api-proxy/internal/clients/piagent"
)

func TestPiCatalog_ConfiguredModelCapabilities(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	api := &PiAgentAPI{store: piagent.NewStore(t.TempDir())}
	models := `{"providers":{"example":{"models":[
		{"id":"reasoning","reasoning":true,"thinkingLevelMap":{"high":"strong","medium":null,"max":"max"}},
		{"id":"ordinary","reasoning":true},
		{"id":"off","reasoning":false,"thinkingLevelMap":{"high":"high"}},
		{"id":"overridden","reasoning":false}
	],"modelOverrides":{"reasoning":{"thinkingLevelMap":{"low":null,"xhigh":"extended"}},
		"overridden":{"reasoning":true,"thinkingLevelMap":{"off":null}},"builtin":{"name":"Built-in"}}}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	var entry AgentCatalogEntry
	populatePiAgentModels(api, &entry)
	if entry.ConfigError != "" || entry.DefaultModel != "" || !slices.Contains(entry.ThinkingLevels, "max") {
		t.Fatalf("目录或默认配置异常：%+v", entry)
	}
	want := map[string][]string{
		"example/reasoning":  {"off", "minimal", "high", "xhigh", "max"},
		"example/ordinary":   {"off", "minimal", "low", "medium", "high"},
		"example/off":        {"off"},
		"example/overridden": {"minimal", "low", "medium", "high"},
		"example/builtin":    nil,
	}
	for _, m := range entry.Models {
		levels, ok := want[m.ID]
		if !ok || !slices.Equal(levels, m.ThinkingLevels) || (levels == nil) != (m.ThinkingLevels == nil) {
			t.Fatalf("%s 可选等级 %v，期望 %v", m.ID, m.ThinkingLevels, levels)
		}
		delete(want, m.ID)
	}
	if len(want) != 0 {
		t.Fatalf("目录缺少模型：%v", want)
	}
}
