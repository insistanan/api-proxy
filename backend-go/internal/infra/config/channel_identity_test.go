package config

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"testing"
)

func TestFindChannelByIDForKind_PreservesScopeIndexAndSnapshot(t *testing.T) {
	cm := &ConfigManager{config: Config{
		Upstream: []UpstreamConfig{
			{ID: "removed", Status: ChannelStatusDeleted},
			{ID: "target", APIKeys: []string{"original-key"}},
		},
	}}
	located, found, err := cm.FindChannelByIDForKind("messages", "target")
	if err != nil || !found || located.Index != 1 || located.Kind != "messages" {
		t.Fatalf("应定位到 Messages 渠道原下标 1，得到协议 %q、下标 %d、found=%t、err=%v", located.Kind, located.Index, found, err)
	}

	located.Upstream.APIKeys[0] = "changed-key"
	again, found, err := cm.FindChannelByIDForKind("messages", "target")
	if err != nil || !found || len(again.Upstream.APIKeys) != 1 || again.Upstream.APIKeys[0] != "original-key" {
		t.Fatal("修改返回的渠道不应污染配置快照")
	}
	if _, found, err := cm.FindChannelByIDForKind("responses", "target"); err != nil || found {
		t.Fatalf("不应从其他协议查到渠道，得到 found=%t、err=%v", found, err)
	}
	if _, _, err := cm.FindChannelByIDForKind("unknown", "target"); !IsConfigError(err) {
		t.Fatalf("未知协议应返回配置错误，得到 %v", err)
	}
}

func TestGetChannelAtIndex_PreservesDeletedSlotsAndSnapshot(t *testing.T) {
	cm := &ConfigManager{config: Config{Upstream: []UpstreamConfig{
		{ID: "removed", Name: "已删除渠道", Status: ChannelStatusDeleted},
		{ID: "active", APIKeys: []string{"key"}},
	}}}
	deleted, err := cm.GetChannelAtIndex("messages", 0)
	if err != nil || deleted == nil || deleted.Name != "已删除渠道" || deleted.Status != ChannelStatusDeleted {
		t.Fatalf("下标读取应保留删除占位，错误: %v", err)
	}
	active, err := cm.GetChannelAtIndex("messages", 1)
	if err != nil || active == nil || len(active.APIKeys) != 1 {
		t.Fatalf("应读取第二个渠道，错误: %v", err)
	}
	active.APIKeys[0] = "changed"
	if cm.config.Upstream[1].APIKeys[0] != "key" {
		t.Fatal("返回的渠道不应共享已发布配置中的切片")
	}
	if missing, err := cm.GetChannelAtIndex("messages", 2); err != nil || missing != nil {
		t.Fatalf("有效协议中下标越界应返回未找到，错误: %v", err)
	}
	if _, err := cm.GetChannelAtIndex("unknown", 2); !IsConfigError(err) {
		t.Fatalf("无效协议应优先返回配置错误: %v", err)
	}
}

func TestUpdateChannel_RejectsMismatchedIdentityWithoutWriting(t *testing.T) {
	for _, kind := range allChannelKinds {
		t.Run(kind, func(t *testing.T) {
			cm := newTransactionTestManager(t, kind)
			before := cm.GetConfig()
			disk, err := os.ReadFile(cm.configFile)
			if err != nil {
				t.Fatal(err)
			}
			expected, name := "second", "must-not-be-written"
			_, err = cm.UpdateChannel(kind, 0, UpstreamUpdate{ExpectedChannelID: &expected, Name: &name})
			if !errors.Is(err, ErrChannelIdentityConflict) {
				t.Fatalf("身份错位应返回冲突，得到 %v", err)
			}
			afterDisk, err := os.ReadFile(cm.configFile)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, cm.GetConfig()) || !bytes.Equal(disk, afterDisk) {
				t.Fatal("身份冲突不得修改配置或磁盘")
			}
			expected = "first"
			if _, err := cm.UpdateChannel(kind, 0, UpstreamUpdate{ExpectedChannelID: &expected, Name: &name}); err != nil {
				t.Fatalf("身份一致时应允许更新: %v", err)
			}
		})
	}
}
