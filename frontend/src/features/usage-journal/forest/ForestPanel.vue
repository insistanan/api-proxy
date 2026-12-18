<template>
  <section class="space-y-4">
    <DraftGuard :dirty="dirty || moving" :busy="saving" guard-updates />
    <ConfirmDialog v-bind="confirmDialog" />
    <UiAlert v-if="loadError" type="error"
      >{{ loadError }} <UiButton variant="text" @click="refresh()">重试</UiButton></UiAlert
    >
    <UiAlert v-if="operationError && (!selected || moving)" type="error">{{ operationError }}</UiAlert>
    <template v-if="world">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="font-serif text-2xl font-semibold">我的森林</h2>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ formatNumber(totalTrees) }} 棵树 · 由用量积累、专注和休息获得
          </p>
          <button
            v-if="careTrees.length"
            class="mt-2 min-h-10 text-sm text-warning underline underline-offset-4"
            :disabled="saving"
            @click="nextCare"
          >
            {{ careCounts.damaged }} 棵待照料 · {{ careCounts.destroyed }} 处待重种 →
          </button>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <UiButton variant="text" @click="leaveFor(() => emit('collection'))">Lv. {{ world.level }} · 成就</UiButton
          ><UiButton variant="outlined" @click="timerOpen = true">{{
            timer?.mode ? '查看计时' : timer?.waitStarted ? '正在等待 Agent' : '专注与休息计时'
          }}</UiButton>
        </div>
      </header>
      <p v-if="world.catchingUp" role="status" class="text-xs text-muted-foreground">正在同步森林成长记录…</p>
      <UiAlert v-if="world.syncIssue" type="warning">森林更新暂时遇到问题，请稍后刷新。</UiAlert>
      <AutoBreakBanner v-if="!timerOpen" />
      <div class="panel-surface overflow-hidden">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3">
          <p class="text-sm text-muted-foreground">点击树木查看详情、修改外观或移动位置</p>
          <div class="flex gap-2">
            <UiButton size="small" variant="text" @click="directoryOpen = true">树木列表</UiButton
            ><UiButton
              v-if="world.latest"
              size="small"
              variant="text"
              :disabled="saving"
              @click="locate(world.latest.id)"
              >定位最新树木</UiButton
            >
          </div>
        </div>
        <div
          v-if="equip"
          class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted p-3 text-sm"
          role="status"
        >
          <span>为「{{ equip.name }}」选一棵树，预览后保存</span
          ><UiButton variant="text" size="small" :disabled="saving" @click="cancelEquip">取消佩戴</UiButton>
        </div>
        <div
          v-if="moving"
          class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted p-3 text-sm"
          role="status"
        >
          <span>{{ placementError || '点击地图或用方向键调整落点，确认放置后保存。' }}</span>
          <div class="flex gap-2">
            <UiButton
              size="small"
              :disabled="saving || !placing || !!placementError"
              :loading="saving"
              @click="commitPosition"
              >确认放置</UiButton
            ><UiButton size="small" variant="text" :disabled="saving" @click="cancelMove">取消</UiButton>
          </div>
        </div>
        <div
          class="relative h-[min(var(--forest-height),72svh)] min-h-[320px]"
          :style="{ '--forest-height': `${forestHeight(scene?.trees.length ?? 0)}px` }"
        >
          <ForestCanvas
            v-if="scene"
            ref="map"
            :scene="scene"
            :selected="selectedId"
            :preview="preview"
            :moving="moving"
            :placing="placing"
            :busy="saving"
            @select="chooseTree"
            @place="placing = $event"
            @commit="commitPosition"
            @cancel="cancelMove"
          />
          <p v-else-if="!loadError" role="status" class="p-12 text-center text-muted-foreground">正在展开森林…</p>
          <div
            v-if="scene && !scene.trees.length"
            class="pointer-events-none absolute inset-x-6 top-24 mx-auto max-w-sm rounded-card bg-popover/95 p-5 text-center"
          >
            <h3 class="text-lg font-semibold">还没有树木</h3>
            <p class="mt-2 text-sm text-muted-foreground">
              积累用量，或完成专注与休息计时，即可获得树木。下方可查看生长进度。
            </p>
          </div>
          <TreeSidebar
            v-if="selected && !moving"
            v-model:draft="draft"
            :tree="selected"
            :world="world"
            :dirty="dirty"
            :busy="saving"
            :error="operationError"
            :time-zone="timeZone"
            @close="chooseTree()"
            @save="saveTree"
            @move="startMove"
            @recover="recover"
            @shop="leaveFor(() => emit('shop'))"
          />
        </div>
        <ForestProgress v-if="scene" :world="world" />
        <footer class="border-t border-border px-4 py-3 text-xs leading-5 text-muted-foreground">
          拖动平移 · 右上角滑杆或加减按钮缩放 · 双指缩放 · 方向键平移 · 归林查看全景
        </footer>
      </div>
    </template>
    <AppDialog v-model="timerOpen" title="专注与休息计时"><ForestTimer @changed="refresh()" /></AppDialog>
    <AppDialog v-model="directoryOpen" title="寻找一棵树"
      ><TreeList
        v-if="scene"
        :trees="scene.trees"
        :selected="selectedId"
        :accessories="accessories"
        @select="chooseFromList"
    /></AppDialog>
  </section>
</template>
<script setup lang="ts">
import { storeToRefs } from 'pinia'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { apiErrorText } from '@/shared/services/http'
import type { ForestPoint, ForestTree } from '@/types/forest'
import { formatNumber } from '@/shared/utils/format'
import { countTrees } from '@/features/usage-journal/presentation'
import ForestCanvas from '@/features/usage-journal/forest/ForestCanvas.vue'
import ForestTimer from '@/features/usage-journal/forest/ForestTimer.vue'
import ForestProgress from '@/features/usage-journal/forest/ForestProgress.vue'
import AutoBreakBanner from '@/features/usage-journal/forest/AutoBreakBanner.vue'
import TreeSidebar from '@/features/usage-journal/forest/TreeSidebar.vue'
import TreeList from '@/features/usage-journal/forest/TreeList.vue'
import { forestApi, useForest } from '@/features/usage-journal/forest/store'
import { placementIssue } from '@/features/usage-journal/forest/hit-test'
import { forestHeight } from '@/features/usage-journal/forest/render/viewport'
const props = defineProps<{ timeZone: string; targetTree: number }>()
const emit = defineEmits<{ collection: []; shop: [] }>()
const forest = useForest(),
  route = useRoute(),
  router = useRouter()
const { world, scene, timer } = storeToRefs(forest)
const { askConfirm, dialog: confirmDialog } = useConfirm()
const map = ref<InstanceType<typeof ForestCanvas>>()
const selectedId = ref(0),
  directoryOpen = ref(false),
  timerOpen = ref(route.query.timer === '1'),
  moving = ref(false),
  placing = ref<ForestPoint>()
const draft = ref({ name: '', style: 0, accessory: '' })
const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
const saving = ref(false),
  loadError = ref(''),
  operationError = ref('')
const selected = computed(() => scene.value?.trees.find(tree => tree.id === selectedId.value))
const totalTrees = computed(() => countTrees(world.value?.counts ?? {}))
const accessories = computed(() => world.value?.ornaments.filter(item => item.category === 'accessory') ?? [])
const equip = computed(() => accessories.value.find(item => item.id === route.query.equip && item.owned))
const careTrees = computed(
  () => scene.value?.trees.filter(tree => tree.condition !== 'healthy').sort((a, b) => a.id - b.id) ?? []
)
const careCounts = computed(() => {
  let damaged = 0
  let destroyed = 0
  for (const tree of careTrees.value) {
    if (tree.condition === 'damaged') damaged++
    else if (tree.condition === 'destroyed') destroyed++
  }
  return { damaged, destroyed }
})
const preview = computed(() =>
  selected.value
    ? { ...selected.value, ...draft.value, ...(moving.value && placing.value ? placing.value : {}) }
    : undefined
)
const placementError = computed(() =>
  scene.value && placing.value ? placementIssue(placing.value, selectedId.value, scene.value) : ''
)
let active = true
let refreshing: Promise<boolean> | undefined
function resetDraft(tree?: ForestTree) {
  draft.value = tree
    ? { name: tree.name, style: tree.style, accessory: tree.accessory }
    : { name: '', style: 0, accessory: '' }
  markSaved()
}
function leaveFor(action: () => void) {
  if (saving.value) return
  if (!dirty.value && !moving.value) {
    action()
    return
  }
  askConfirm({
    message: '当前有未保存的树木修改，放弃修改并继续吗？',
    confirmText: '放弃修改',
    action: () => {
      if (selected.value) resetDraft(selected.value)
      else markSaved()
      moving.value = false
      placing.value = undefined
      action()
    }
  })
}
function select(tree?: ForestTree) {
  selectedId.value = tree?.id ?? 0
  moving.value = false
  placing.value = undefined
  operationError.value = ''
  resetDraft(tree)
  if (tree && equip.value) draft.value.accessory = equip.value.id
  if (tree) void nextTick().then(() => map.value?.flyTo(tree))
}
function chooseTree(tree?: ForestTree) {
  if (tree?.id === selectedId.value) return
  leaveFor(() => select(tree))
}
function chooseFromList(tree: ForestTree) {
  if (tree.id === selectedId.value) {
    directoryOpen.value = false
    map.value?.flyTo(tree)
    return
  }
  leaveFor(() => {
    directoryOpen.value = false
    select(tree)
  })
}
async function locate(id: number) {
  try {
    if (!scene.value?.trees.some(tree => tree.id === id)) await forest.loadScene(true)
    if (!active) return
    const tree = scene.value?.trees.find(tree => tree.id === id)
    if (!tree) throw new Error('这棵树暂时无法定位，请刷新后重试。')
    if (tree.id === selectedId.value) map.value?.flyTo(tree)
    else chooseTree(tree)
  } catch (cause) {
    if (active) loadError.value = apiErrorText(cause)
  }
}
function nextCare() {
  const trees = careTrees.value
  if (!trees.length) return
  chooseTree(trees.find(tree => tree.id > selectedId.value) ?? trees[0])
}
async function refresh(committed = false): Promise<boolean> {
  if (refreshing) {
    await refreshing
    if (!committed) return !loadError.value
  }
  loadError.value = ''
  refreshing = (async () => {
    try {
      await forest.load()
      if (active) await forest.loadScene(committed)
      return true
    } catch (cause) {
      if (active) loadError.value = `${committed ? '已保存，刷新失败：' : ''}${apiErrorText(cause)}`
      return false
    }
  })()
  try {
    return await refreshing
  } finally {
    refreshing = undefined
  }
}
async function mutate(action: () => Promise<unknown>, done?: () => Promise<void> | void) {
  if (saving.value) return
  saving.value = true
  operationError.value = ''
  try {
    await action()
    markSaved()
    moving.value = false
    placing.value = undefined
    if (done) {
      try {
        await done()
      } catch (cause) {
        operationError.value = `已保存，界面更新失败：${apiErrorText(cause)}`
      }
    }
    const refreshed = await refresh(true)
    if (refreshed && selected.value) resetDraft(selected.value)
    return true
  } catch (cause) {
    operationError.value = apiErrorText(cause)
    return false
  } finally {
    saving.value = false
  }
}
async function saveTree() {
  const tree = selected.value
  if (!tree || !dirty.value) return
  const saved = await mutate(() => forestApi.treeEdit(tree.id, { ...draft.value, name: draft.value.name.trim() }))
  if (saved) {
    await nextTick()
    try {
      await clearEquip()
    } catch (cause) {
      operationError.value = `已保存，界面更新失败：${apiErrorText(cause)}`
    }
  }
}
function recover() {
  const tree = selected.value
  if (tree)
    leaveFor(() => {
      void mutate(
        () => forestApi.recover(tree),
        () => {
          select()
        }
      )
    })
}
function startMove() {
  leaveFor(() => {
    if (!selected.value) return
    resetDraft(selected.value)
    moving.value = true
    placing.value = { x: selected.value.x, y: selected.value.y }
    void nextTick(() => map.value?.focus())
  })
}
function cancelMove() {
  if (!saving.value) {
    moving.value = false
    placing.value = undefined
  }
}
function commitPosition() {
  if (!moving.value || !placing.value || !selected.value || placementError.value) return
  const id = selected.value.id,
    point = { ...placing.value }
  return mutate(() => forestApi.treeEdit(id, point))
}
async function clearEquip() {
  if (route.query.equip) await router.replace({ query: { ...route.query, equip: undefined } })
}
function cancelEquip() {
  leaveFor(() => {
    select()
    void nextTick()
      .then(clearEquip)
      .catch(cause => {
        operationError.value = apiErrorText(cause)
      })
  })
}
watch(
  () => props.targetTree,
  id => {
    if (id) void locate(id)
  }
)
watch(
  () => world.value?.revision,
  () => {
    if (active)
      void forest.loadScene().catch(cause => {
        loadError.value = apiErrorText(cause)
      })
  }
)
watch(
  () => route.query.timer,
  value => {
    if (value === '1') timerOpen.value = true
  }
)
watch(timerOpen, async value => {
  if (!value) {
    try {
      await forest.refreshTimer()
    } catch (cause) {
      if (active) operationError.value = `计时状态读取失败：${apiErrorText(cause)}`
    }
  }
  if (active && !timerOpen.value && route.query.timer === '1') {
    try {
      await router.replace({ query: { ...route.query, timer: undefined } })
    } catch (cause) {
      operationError.value = apiErrorText(cause)
    }
  }
})
watch(
  () => route.query.equip,
  value => {
    if (value && selected.value) leaveFor(() => select(selected.value))
  }
)
onMounted(async () => {
  await refresh()
  if (props.targetTree && active) await locate(props.targetTree)
})
onUnmounted(() => {
  active = false
})
defineExpose({ refresh })
</script>
