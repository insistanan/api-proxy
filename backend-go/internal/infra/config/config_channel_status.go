// 渠道顺序与生命周期：状态分组、促销和优先级调整。
package config

import (
	"fmt"
	"log"
	"sort"
	"time"
)

// reorderOp 重新排序渠道优先级（调用方必须持锁）
func reorderOp(upstreams []UpstreamConfig, order []int, label string) error {
	if len(order) == 0 {
		return proxyConfigErrorf("排序数组不能为空")
	}
	seen := make([]bool, len(upstreams))
	for _, idx := range order {
		if idx < 0 || idx >= len(upstreams) || upstreams[idx].Status == ChannelStatusDeleted {
			return fmt.Errorf("%w: 渠道索引 %d", ErrChannelNotFound, idx)
		}
		if seen[idx] {
			return proxyConfigErrorf("重复的渠道索引: %d", idx)
		}
		seen[idx] = true
	}
	applyChannelOrder(upstreams, order, seen)
	log.Printf("[Config-Reorder] 已更新 %s 渠道优先级顺序 (%d 个显式渠道，%d 个总渠道)", label, len(order), len(upstreams))
	return nil
}

// 排序和跨分组拖动都只提交可见渠道，未提交的渠道保留原相对顺序。
func applyChannelOrder(upstreams []UpstreamConfig, order []int, seen []bool) {
	all := make([]int, len(order), len(upstreams))
	copy(all, order)
	for index := range upstreams {
		if !seen[index] {
			all = append(all, index)
		}
	}
	sortChannelIndexes(upstreams, all[len(order):])
	assignChannelPriorities(upstreams, all)
}

func moveChannelToStatusPoolTail(upstreams []UpstreamConfig, targetIndex int) {
	ordered := make([]int, 0, len(upstreams)-1)
	for index := range upstreams {
		if index != targetIndex && upstreamPriorityScope(&upstreams[index]) == upstreamPriorityScope(&upstreams[targetIndex]) {
			ordered = append(ordered, index)
		}
	}
	sortChannelIndexes(upstreams, ordered)
	// 先把目标放在尾部，再稳定分组；它在目标状态分组中仍排最后。
	ordered = append(ordered, targetIndex)
	sort.SliceStable(ordered, func(i, j int) bool {
		return channelStatusPool(&upstreams[ordered[i]]) < channelStatusPool(&upstreams[ordered[j]])
	})
	for priority, index := range ordered {
		upstreams[index].Priority = priority + 1
	}
}

func sortChannelIndexes(upstreams []UpstreamConfig, indexes []int) {
	sort.SliceStable(indexes, func(i, j int) bool {
		left, right := indexes[i], indexes[j]
		leftPriority, rightPriority := upstreams[left].Priority, upstreams[right].Priority
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		return left < right
	})
}

// 每个分组独立编号；排序只改变优先级，不移动被会话与日志引用的数组位置。
func assignChannelPriorities(upstreams []UpstreamConfig, order []int) (changed bool) {
	priorities := make(map[string]int)
	for _, index := range order {
		channel := &upstreams[index]
		scope := upstreamPriorityScope(channel)
		priorities[scope]++
		if channel.Priority != priorities[scope] {
			channel.Priority = priorities[scope]
			changed = true
		}
	}
	return changed
}

func channelStatusPool(upstream *UpstreamConfig) int {
	switch upstream.Status {
	case ChannelStatusSuspended:
		return 1
	case ChannelStatusDisabled, ChannelStatusDeprecated, ChannelStatusDeleted:
		return 2
	default:
		return 0
	}
}

// setStatusOp 设置渠道状态（调用方必须持锁）
func setStatusOp(upstreams []UpstreamConfig, index int, status string, label string) error {
	if index < 0 || index >= len(upstreams) {
		return fmt.Errorf("%w: 上游索引 %d", ErrChannelNotFound, index)
	}
	previousPool := channelStatusPool(&upstreams[index])
	if err := setUpstreamStatus(&upstreams[index], status, time.Now()); err != nil {
		return err
	}
	if previousPool != channelStatusPool(&upstreams[index]) {
		moveChannelToStatusPoolTail(upstreams, index)
	}
	finalStatus := upstreams[index].Status
	if finalStatus == "suspended" || finalStatus == "deprecated" {
		log.Printf("[Config-Status] 已清除渠道 [%d] %s 的促销期", index, upstreams[index].Name)
	}
	log.Printf("[Config-Status] 已设置 %s 渠道 [%d] %s 状态为: %s", label, index, upstreams[index].Name, finalStatus)
	return nil
}

// setPromotionOp 设置渠道促销期（调用方必须持锁）
func setPromotionOp(upstreams []UpstreamConfig, index int, duration time.Duration, count int, label string) error {
	if index < 0 || index >= len(upstreams) {
		return fmt.Errorf("%w: 上游索引 %d", ErrChannelNotFound, index)
	}
	upstream := &upstreams[index]
	if duration < 0 || count < 0 {
		return proxyConfigErrorf("促销时长和次数不能为负数")
	}
	upstream.PromotionUntil = nil
	upstream.PromotionCount = count
	if duration > 0 {
		until := time.Now().Add(duration)
		upstream.PromotionUntil = &until
	}
	if duration > 0 || count > 0 {
		log.Printf("[Config-Promotion] 已设置 %s 渠道 [%d] %s 促销限制: 时长=%v, 次数=%d", label, index, upstream.Name, duration, count)
	} else {
		log.Printf("[Config-Promotion] 已清除 %s 渠道 [%d] %s 的促销期", label, index, upstream.Name)
	}
	return nil
}
