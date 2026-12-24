package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// jsonFieldTypes 收集结构体（含匿名内嵌）导出字段的 JSON 名称与类型；
// 用于发现新增字段后遗漏 DTO、更新镜像或拆分配置分类。
func jsonFieldTypes(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Anonymous && f.Type.Kind() == reflect.Struct {
				walk(f.Type)
				continue
			}
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if name == "" {
				name = f.Name
			}
			out[name] = f.Type
		}
	}
	walk(t)
	return out
}

func TestChannelDTO_MirrorsPersistedFields(t *testing.T) {
	config := jsonFieldTypes(reflect.TypeOf(UpstreamConfig{}))
	dto := jsonFieldTypes(reflect.TypeOf(ChannelDTO{}))
	// 未暴露给管理接口的字段须在此显式登记，避免新增字段被静默丢弃。
	internalOnly := []string{"enablePreviousResponseID", "historicalApiKeys", "includeHistoryThinking"}
	computed := []string{"effectiveConcurrency", "index", "kind", "latency"}
	for name, typ := range config {
		if slices.Contains(internalOnly, name) {
			continue
		}
		dtoType, ok := dto[name]
		require.True(t, ok, "UpstreamConfig 字段 %s 未出现在 ChannelDTO 中", name)
		require.Equal(t, typ, dtoType, "ChannelDTO 字段 %s 类型与 UpstreamConfig 不一致", name)
	}
	for name := range dto {
		if slices.Contains(computed, name) {
			continue
		}
		_, ok := config[name]
		require.True(t, ok, "ChannelDTO 字段 %s 没有对应的 UpstreamConfig 字段", name)
	}
}

func TestUpstreamUpdate_MirrorsConfigFields(t *testing.T) {
	config := jsonFieldTypes(reflect.TypeOf(UpstreamConfig{}))
	update := jsonFieldTypes(reflect.TypeOf(UpstreamUpdate{}))
	notUpdatable := []string{"builtinProvider", "historicalApiKeys", "id"}
	updateOnly := []string{"expectedChannelId"}
	for name, typ := range config {
		if slices.Contains(notUpdatable, name) {
			continue
		}
		updateType, ok := update[name]
		require.True(t, ok, "UpstreamConfig 字段 %s 未出现在 UpstreamUpdate 中", name)
		compatible := updateType == typ || updateType == reflect.PointerTo(typ)
		require.True(t, compatible, "UpstreamUpdate 字段 %s 类型 %v 无法承载 %v", name, updateType, typ)
	}
	for name := range update {
		if slices.Contains(updateOnly, name) {
			continue
		}
		_, ok := config[name]
		require.True(t, ok, "UpstreamUpdate 字段 %s 没有对应的 UpstreamConfig 字段", name)
	}
}

func TestSettingsSplit_MirrorsCoreSettings(t *testing.T) {
	settings := jsonFieldTypes(reflect.TypeOf(SettingsConfig{}))
	disk := jsonFieldTypes(reflect.TypeOf(coreSettingsDisk{}))
	split := []string{"prompts", "extensions"}
	for name, typ := range settings {
		if slices.Contains(split, name) {
			continue
		}
		diskType, ok := disk[name]
		require.True(t, ok, "SettingsConfig 字段 %s 既不在 coreSettingsDisk 也不在拆分文件", name)
		require.Equal(t, typ, diskType, "coreSettingsDisk 字段 %s 类型与 SettingsConfig 不一致", name)
	}
	for name := range disk {
		_, ok := settings[name]
		require.True(t, ok, "coreSettingsDisk 字段 %s 没有对应的 SettingsConfig 字段", name)
	}
	require.Equal(t, []string{"prompts.json", "extensions.json", "insights.json", "official-skills.json"}, splitFileNames)
}
