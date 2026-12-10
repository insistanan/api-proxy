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
	seen := make(map[int]bool)
	for _, idx := range order {
		if idx < 0 || idx >= len(upstreams) {
			return fmt.Errorf("%w: 渠道索引 %d", ErrChannelNotFound, idx)
		}
		if seen[idx] {
			return proxyConfigErrorf("重复的渠道索引: %d", idx)
		}
		seen[idx] = true
	}
	// UI 仅传入故障转移序列。将未提交渠道按当前顺序补齐，保证全量优先级连续且唯一。
	allOrder := make([]int, 0, len(upstreams))
	allOrder = append(allOrder, order...)
	remaining := make([]int, 0, len(upstreams)-len(order))
	for index := range upstreams {
		if !seen[index] {
			remaining = append(remaining, index)
		}
	}
	sortChannelIndexes(upstreams, remaining)
	allOrder = append(allOrder, remaining...)
	assignChannelPriorities(upstreams, allOrder)
	log.Printf("[Config-Reorder] 已更新 %s 渠道优先级顺序 (%d 个显式渠道，%d 个总渠道)", label, len(order), len(allOrder))
	return nil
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
		leftPriority, rightPriority := GetChannelPriority(&upstreams[left], left), GetChannelPriority(&upstreams[right], right)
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
	switch GetChannelStatus(upstream) {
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

// consumePromotionOp 消费促销计数（调用方必须持锁），返回是否需要保存
func consumePromotionOp(upstreams []UpstreamConfig, index int, label string) bool {
	if index < 0 || index >= len(upstreams) {
		return false
	}
	upstream := &upstreams[index]
	if upstream.PromotionCount <= 0 || !IsChannelInPromotion(upstream) {
		return false
	}
	upstream.PromotionCount--
	if upstream.PromotionCount == 0 {
		upstream.PromotionUntil = nil
		log.Printf("[Config-Promotion] %s渠道 [%d] %s 促销次数已用完，自动清除促销状态", label, index, upstream.Name)
	}
	return true
}
