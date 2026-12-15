import { defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import { ApiError, apiRequest } from '@/shared/services/http'
import type {
  ForestDay,
  ForestEvent,
  ForestEventFeed,
  ForestEventEffects,
  ForestScene,
  ForestResources,
  ForestTimer,
  ForestTree,
  ForestWorld
} from '@/types/forest'

export const kinds = ['usage', 'focus', 'rest'] as const
export const labels = { usage: '常青林', focus: '月光林', rest: '休憩林' } as const
export const origins = {
  usage: '在灵感流动时萌芽',
  focus: '长在认真投入的时光里',
  rest: '在好好休息之后来到林间'
} as const
export const styles = {
  usage: ['橡树', '云杉', '白桦', '山樱', '糖枫', '垂柳'],
  focus: ['银叶桉', '月杉', '双生榉', '钻天杨', '月光桂'],
  rest: ['榕树', '紫藤树', '白玉兰', '卧枝松', '银杏']
}
export const treeName = (tree: ForestTree) => tree.name || styles[tree.kind][tree.style]
export const conditionNames = { healthy: '枝叶舒展', damaged: '枝叶受损', destroyed: '只剩残桩' } as const
export const hasMaterials = (available: ForestResources, cost: ForestResources) =>
  available.wood >= cost.wood && available.seeds >= cost.seeds && available.dew >= cost.dew
export const resourceText = (value: ForestResources) =>
  [value.wood && `${value.wood} 枝木`, value.seeds && `${value.seeds} 花种`, value.dew && `${value.dew} 晨露`]
    .filter(Boolean)
    .join(' · ')
export function effectItems(effects: ForestEventEffects) {
  return [
    { value: effects.points, label: '成就点' },
    { value: effects.wood, label: '枝木' },
    { value: effects.seeds, label: '花种' },
    { value: effects.dew, label: '晨露' },
    { value: -effects.damaged, label: '棵树受损' },
    { value: -effects.destroyed, label: '棵树被毁' },
    { value: effects.restored, label: '棵树恢复' }
  ]
    .filter(item => item.value)
    .map(item => ({
      ...item,
      loss: item.value < 0,
      text: `${item.value > 0 ? '+' : '−'}${Math.abs(item.value)} ${item.label}`
    }))
}

export async function formatTimerActionError(cause: unknown, refreshTimer: () => Promise<void>): Promise<string> {
  const message = cause instanceof Error ? cause.message : String(cause)
  if (cause instanceof ApiError && cause.status === 409) {
    try {
      await refreshTimer()
    } catch (refreshError) {
      return `${message}；同步失败：${refreshError instanceof Error ? refreshError.message : String(refreshError)}`
    }
  }
  return message
}

export const useForest = defineStore('usage-forest', () => {
  const world = shallowRef<ForestWorld>()
  const scene = shallowRef<ForestScene>()
  let sceneRequest = 0
  let scenePromise: Promise<ForestScene | undefined> | undefined
  let scenePromiseTarget: number | undefined
  async function loadScene(force = false) {
    const targetRevision = world.value?.revision
    if (!force && scene.value && targetRevision === scene.value.revision) return scene.value
    if (!force && scenePromise && targetRevision !== undefined && scenePromiseTarget === targetRevision)
      return scenePromise
    const generation = lifetime
    const current = ++sceneRequest
    const run = (async () => {
      try {
        const value = await forestApi.scene(force ? undefined : scene.value?.revision)
        if (generation === lifetime && current === sceneRequest && value) scene.value = value
        return scene.value
      } finally {
        if (current === sceneRequest) {
          scenePromise = undefined
          scenePromiseTarget = undefined
        }
      }
    })()
    scenePromise = run
    scenePromiseTarget = targetRevision
    return run
  }
  function clearScene() {
    sceneRequest++
    scenePromise = undefined
    scenePromiseTarget = undefined
    scene.value = undefined
  }
  const timer = shallowRef<ForestTimer>()
  const receivedAt = ref(0)
  const syncError = ref('')
  const newsError = ref('')
  let request = 0
  let lifetime = 0
  function acceptTimer(value: ForestTimer) {
    const old = timer.value
    if (
      !old ||
      value.revision > old.revision ||
      (value.revision === old.revision && value.serverNow >= old.serverNow)
    ) {
      timer.value = value
      receivedAt.value = Date.now()
      syncError.value = ''
    }
  }
  async function load() {
    const generation = lifetime
    const current = ++request
    const value = await apiRequest<ForestWorld>('/forest/world')
    if (generation === lifetime && current === request) {
      acceptTimer(value.timer)
      world.value = value
    }
    return value
  }
  async function command(action: string, minutes = 0) {
    if (!timer.value) throw new Error('计时状态尚未加载')
    const generation = lifetime
    const value = await apiRequest<ForestTimer>('/forest/timer', {
      method: 'POST',
      body: JSON.stringify({ action, minutes, revision: timer.value.revision })
    })
    if (generation === lifetime) acceptTimer(value)
  }
  async function autoBreak(action: 'snooze' | 'enable' | 'disable') {
    if (!timer.value) throw new Error('计时状态尚未加载')
    const generation = lifetime
    const value = await forestApi.autoBreak(action, timer.value.revision)
    if (generation === lifetime) acceptTimer(value)
  }
  async function refreshTimer() {
    const generation = lifetime
    try {
      const value = await apiRequest<ForestTimer>('/forest/timer')
      if (generation === lifetime) acceptTimer(value)
    } catch (cause) {
      if (generation === lifetime && (!(cause instanceof ApiError && cause.status === 503) || timer.value)) {
        syncError.value = `计时同步暂时不可用。 ${cause instanceof Error ? cause.message : String(cause)}`
      }
      throw cause
    }
  }
  function reset() {
    lifetime++
    request++
    world.value = undefined
    clearScene()
    timer.value = undefined
    receivedAt.value = 0
    syncError.value = ''
    newsError.value = ''
  }
  return {
    world,
    scene,
    timer,
    receivedAt,
    syncError,
    newsError,
    load,
    loadScene,
    clearScene,
    command,
    autoBreak,
    refreshTimer,
    reset
  }
})

export const forestApi = {
  visit: () => apiRequest<null>('/forest/visit', { method: 'POST' }),
  recover: (tree: ForestTree) =>
    apiRequest<null>(`/forest/trees/${tree.id}/recover`, {
      method: 'POST',
      body: JSON.stringify({ revision: tree.conditionRevision })
    }),
  events: (after = 0) => apiRequest<ForestEventFeed>(`/forest/events?after=${after}`),
  event: (id: string) => apiRequest<ForestEvent>(`/forest/events/${encodeURIComponent(id)}`),
  tree: (id: number) => apiRequest<ForestTree>(`/forest/trees/${id}`),
  scene: (since?: number) =>
    apiRequest<ForestScene | null>(`/forest/scene${since === undefined ? '' : `?since=${since}`}`),
  autoBreak: (action: 'snooze' | 'enable' | 'disable', revision: number) =>
    apiRequest<ForestTimer>('/forest/auto-break', { method: 'POST', body: JSON.stringify({ action, revision }) }),
  day: (date: string, after = 0) => apiRequest<ForestDay>(`/forest/days/${encodeURIComponent(date)}?after=${after}`),
  treeEdit: (id: number, input: { name?: string; style?: number; x?: number; y?: number; accessory?: string }) =>
    apiRequest<null>(`/forest/trees/${id}`, { method: 'PATCH', body: JSON.stringify(input) }),
  redeem: (id: string) => apiRequest<null>(`/forest/ornaments/${encodeURIComponent(id)}`, { method: 'POST' })
}
