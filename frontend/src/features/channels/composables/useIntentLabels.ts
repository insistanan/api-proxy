// 意图路由面板共用的分组、任务与难度展示名称。
import { toValue, type MaybeRefOrGetter } from 'vue'
import type { IntentTask } from '@/features/channels/services/intent'

export const tiers = [
  { title: '简单', value: 0 },
  { title: '常规', value: 1 },
  { title: '复杂', value: 2 }
]

export function useIntentLabels(
  pools: MaybeRefOrGetter<{ id: string; name: string }[]>,
  tasks: MaybeRefOrGetter<IntentTask[] | undefined> = () => undefined
) {
  const poolName = (id: string) => toValue(pools).find(pool => pool.id === id)?.name ?? (id || '沿用未命中策略')
  const taskName = (id: string) => toValue(tasks)?.find(task => task.id === id)?.name ?? id
  const tierName = (tier: number) => tiers.find(item => item.value === tier)?.title ?? '未确定'
  return { poolName, taskName, tierName }
}
