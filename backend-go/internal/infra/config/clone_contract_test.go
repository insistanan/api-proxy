package config

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// fillMutable 为导出结构中的切片、映射和指针填入非空内容，确保克隆后的隔离性可被检查。
func fillMutable(value reflect.Value) {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.CanSet() {
			return
		}
		if value.IsNil() {
			value.Set(reflect.New(value.Type().Elem()))
		}
		fillMutable(value.Elem())
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			field := value.Field(i)
			if field.CanSet() {
				fillMutable(field)
			}
		}
	case reflect.Slice:
		if !value.CanSet() {
			return
		}
		if value.IsNil() {
			value.Set(reflect.MakeSlice(value.Type(), 1, 1))
		}
		if value.Len() > 0 {
			fillMutable(value.Index(0))
		}
	case reflect.Map:
		if !value.CanSet() {
			return
		}
		if value.IsNil() {
			value.Set(reflect.MakeMap(value.Type()))
		}
		if value.Len() == 0 {
			entry := reflect.New(value.Type().Elem()).Elem()
			fillMutable(entry)
			value.SetMapIndex(reflect.Zero(value.Type().Key()), entry)
		} else {
			for _, key := range value.MapKeys() {
				entry := reflect.New(value.Type().Elem()).Elem()
				entry.Set(value.MapIndex(key))
				fillMutable(entry)
				value.SetMapIndex(key, entry)
			}
		}
	}
}

func requireIsolated(t *testing.T, path string, original, cloned reflect.Value) {
	t.Helper()
	for original.Kind() == reflect.Interface {
		if original.IsNil() {
			return
		}
		original = original.Elem()
		cloned = cloned.Elem()
	}
	switch original.Kind() {
	case reflect.Pointer:
		if original.IsNil() {
			return
		}
		require.False(t, cloned.IsNil(), "%s: 克隆后指针为空", path)
		require.NotEqual(t, original.Pointer(), cloned.Pointer(), "%s: 克隆与原对象共享指针", path)
		requireIsolated(t, path, original.Elem(), cloned.Elem())
	case reflect.Struct:
		for i := 0; i < original.NumField(); i++ {
			field := original.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			requireIsolated(t, path+"."+field.Name, original.Field(i), cloned.Field(i))
		}
	case reflect.Slice:
		if original.IsNil() {
			return
		}
		require.False(t, cloned.IsNil(), "%s: 克隆后切片为空", path)
		require.Equal(t, original.Len(), cloned.Len(), "%s: 克隆后长度变化", path)
		if original.Len() == 0 {
			return
		}
		require.NotEqual(t, original.UnsafePointer(), cloned.UnsafePointer(), "%s: 克隆与原对象共享切片底层数组", path)
		for i := 0; i < original.Len(); i++ {
			requireIsolated(t, path, original.Index(i), cloned.Index(i))
		}
	case reflect.Map:
		if original.IsNil() {
			return
		}
		require.False(t, cloned.IsNil(), "%s: 克隆后映射为空", path)
		require.NotEqual(t, original.UnsafePointer(), cloned.UnsafePointer(), "%s: 克隆与原对象共享映射", path)
		for _, key := range original.MapKeys() {
			value := cloned.MapIndex(key)
			require.True(t, value.IsValid(), "%s: 克隆缺少键 %v", path, key)
			requireIsolated(t, path, original.MapIndex(key), value)
		}
	}
}

func TestCloneConfig_IsolatesMutableFields(t *testing.T) {
	var original Config
	fillMutable(reflect.ValueOf(&original).Elem())
	cloned := cloneConfig(original)
	requireIsolated(t, "Config", reflect.ValueOf(original), reflect.ValueOf(cloned))
}

func TestCloneSettings_IsolatesMutableFields(t *testing.T) {
	var original SettingsConfig
	fillMutable(reflect.ValueOf(&original).Elem())
	cloned := cloneSettingsConfig(original)
	requireIsolated(t, "SettingsConfig", reflect.ValueOf(original), reflect.ValueOf(cloned))
}

func TestUpstreamClone_IsolatesMutableFields(t *testing.T) {
	var original UpstreamConfig
	fillMutable(reflect.ValueOf(&original).Elem())
	cloned := original.Clone()
	requireIsolated(t, "UpstreamConfig", reflect.ValueOf(original), reflect.ValueOf(*cloned))
}
