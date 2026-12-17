<template>
  <div class="free-pool" :class="{ 'is-collapsed': collapsed, 'is-guided': showGuide }">
    <div class="free-pool-content">
      <header class="free-pool-header">
        <slot name="activity"></slot>
        <button type="button" class="free-pool-toggle" :aria-expanded="!collapsed" @click="collapsed = !collapsed">
          <UiIcon size="18">{{ collapsed ? 'mdi-chevron-right' : 'mdi-chevron-down' }}</UiIcon>
          <div class="min-w-0 text-start">
            <div class="free-pool-title">
              <h3 class="text-sm font-semibold">免费分组</h3>
              <UiBadge size="x-small" variant="tonal">Kilo</UiBadge>
              <UiBadge v-if="showGuide" size="small" color="primary" variant="tonal">从这里开始</UiBadge>
              <span v-if="free.config" class="text-xs text-muted-foreground"
                >{{ free.config.kilo.models.length }} 个模型</span
              >
              <slot name="summary"></slot>
            </div>
            <div class="flex items-center gap-1 text-xs text-muted-foreground">
              <code>free</code>
              <span v-if="free.config">{{ free.config.kilo.manualOrder ? '按列表顺序' : '自动选模' }}</span>
            </div>
          </div>
        </button>
        <div class="free-pool-actions">
          <UiButton
            icon="mdi-content-copy"
            size="small"
            variant="text"
            aria-label="复制免费分组 free"
            @click="copyModel()"
          />
          <UiButton
            size="small"
            :variant="showGuide ? 'flat' : 'outlined'"
            color="primary"
            prepend-icon="mdi-refresh"
            :disabled="blocked || !free.config || !!orderDraft"
            :loading="free.busy && !savingOrder"
            @click="syncModels"
            >刷新模型列表</UiButton
          >
          <span v-if="!free.config" class="text-xs">{{ loading ? '读取中…' : '启用状态未知' }}</span>
          <UiSwitch
            v-else
            :model-value="free.config.kilo.enabled"
            label="启用"
            :disabled="blocked || !!orderDraft"
            :loading="loading || (free.busy && !savingOrder)"
            @update:model-value="setEnabled"
          />
        </div>
      </header>
      <section
        v-if="showGuide"
        class="mx-3 mt-3 rounded-control border border-primary/40 bg-primary/5 p-4 text-sm"
        aria-label="首次使用免费池指引"
      >
        <h4 class="font-semibold text-foreground">Kilo 免费模型使用说明</h4>
        <p class="mt-2 text-muted-foreground">
          免费池接入 Kilo（kilo.ai）提供的免费模型，无需注册 Kilo 账号或配置 Kilo API Key。
        </p>
        <ol class="mt-2 list-decimal space-y-2 pl-5 text-muted-foreground">
          <li>
            <strong class="text-foreground">启用免费池</strong
            >：打开右上方「启用」，点击「刷新模型列表」获取当前免费模型。
          </li>
          <li>
            <strong class="text-foreground">选择模型</strong>：客户端模型名填
            <code>free</code> 即可自动选模；也可复制下方 <code>free/完整模型ID</code>，优先使用对应模型。
          </li>
          <li>
            <strong class="text-foreground">连接网关</strong>：客户端 API Key
            填你的代理密钥（<code>PROXY_ACCESS_KEY</code>）；OpenAI 兼容客户端地址填「网关地址/v1」，Claude Code
            填网关地址，即可开始对话。
          </li>
        </ol>
        <p class="mt-2 text-xs text-muted-foreground">模型可用性与免费政策由 Kilo 决定。</p>
        <UiButton class="mt-3" size="small" variant="outlined" @click="dismissGuide">知道了</UiButton>
      </section>
      <div v-if="!collapsed || error || free.reloadRequired" class="free-pool-body">
        <UiAlert v-if="error || free.reloadRequired" type="error" class="mt-3" role="alert">
          {{ error || '请刷新免费分组配置，核对当前生效的设置。' }}
          <template #append
            ><UiButton size="small" variant="outlined" :loading="loading" :disabled="free.busy" @click="load"
              >刷新配置</UiButton
            ></template
          >
        </UiAlert>
        <template v-if="free.config && !collapsed">
          <UiInput
            v-if="free.config.kilo.models.length > 5 || filter"
            v-model="search"
            label="搜索免费模型"
            prepend-inner-icon="mdi-magnify"
            density="compact"
            hide-details
            clearable
            class="mt-3"
          />
          <div
            v-if="free.config.kilo.models.length > 1 || free.config.kilo.manualOrder"
            class="mt-2 flex flex-wrap items-center gap-2"
          >
            <span class="flex-1 text-xs text-muted-foreground" role="status">{{ orderHint }}</span>
            <UiButton
              v-if="orderDraft && !free.reloadRequired"
              size="small"
              variant="outlined"
              :loading="savingOrder"
              :disabled="blocked || !!filter"
              @click="saveOrder(orderDraft)"
              >保存顺序</UiButton
            >
            <UiButton
              v-else-if="free.config.kilo.manualOrder && !orderDraft"
              size="small"
              variant="text"
              :disabled="blocked"
              @click="saveOrder(free.config.kilo.models, true)"
              >恢复自动</UiButton
            >
          </div>
          <draggable
            tag="ol"
            class="free-models"
            aria-label="免费模型列表"
            :model-value="visibleModels"
            :item-key="modelKey"
            :disabled="!canReorder"
            handle=".free-model-handle"
            :force-fallback="true"
            :fallback-on-body="true"
            :scroll-sensitivity="56"
            :bubble-scroll="false"
            ghost-class="opacity-40"
            @update:model-value="saveOrder"
          >
            <template #item="{ element: model, index }">
              <li class="free-model-row">
                <span
                  v-if="!filter && visibleModels.length > 1"
                  class="free-model-handle"
                  :class="canReorder ? 'cursor-grab active:cursor-grabbing' : 'opacity-50'"
                  title="拖拽调整优先级"
                  aria-hidden="true"
                >
                  <UiIcon size="18">mdi-drag-vertical</UiIcon>
                  <span v-if="free.config?.kilo.manualOrder || orderDraft">{{ index + 1 }}</span>
                </span>
                <code>{{ `free/${model}` }}</code>
                <template v-if="!filter && visibleModels.length > 1">
                  <UiButton
                    icon="mdi-chevron-up"
                    size="x-small"
                    variant="text"
                    :aria-label="`上移 ${model}`"
                    :disabled="!canReorder || index === 0"
                    @click="moveModel(index, -1)"
                  />
                  <UiButton
                    icon="mdi-chevron-down"
                    size="x-small"
                    variant="text"
                    :aria-label="`下移 ${model}`"
                    :disabled="!canReorder || index === visibleModels.length - 1"
                    @click="moveModel(index, 1)"
                  />
                </template>
                <UiButton
                  icon="mdi-content-copy"
                  size="x-small"
                  variant="text"
                  :aria-label="`复制 free/${model}`"
                  @click="copyModel(model)"
                />
              </li>
            </template>
          </draggable>
          <p v-if="!free.config.kilo.models.length" class="py-2 text-xs">暂无免费模型，请刷新模型列表。</p>
          <p v-else-if="!visibleModels.length" class="text-xs text-muted-foreground py-2">没有匹配的模型。</p>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import { computed, onMounted, ref, watch } from 'vue'
import draggable from 'vuedraggable'
import { ApiError } from '@/shared/services/http'
import { useFreeChannelsStore } from '@/features/channels/stores/freeChannels'
import { useChannelStore } from '@/features/channels/stores/channel'
import { CONVERSATION_PROTOCOLS } from '@/features/channels/services/channel-api'
import { useToast } from '@/shared/composables/useToast'
import { useClipboard } from '@/shared/composables/useClipboard'

const free = useFreeChannelsStore()
const channelStore = useChannelStore()
const { showToast } = useToast()
const { copyText } = useClipboard()
const loading = ref(false)
const collapsed = ref(true)
const showGuide = ref(false)
const guideStorageKey = 'api-proxy-free-onboarding-v1'
function dismissGuide() {
  try {
    localStorage.setItem(guideStorageKey, 'done')
    showGuide.value = false
  } catch {
    showToast('无法保存引导状态，请检查浏览器存储权限', 'error')
  }
}
const error = ref('')
const search = ref<string | null>('')
const filter = computed(() => (search.value ?? '').trim().toLowerCase())
const orderDraft = ref<string[] | null>(null)
const savingOrder = ref(false)
const blocked = computed(() => loading.value || savingOrder.value || free.busy || free.reloadRequired)
const visibleModels = computed(() => {
  const models = orderDraft.value ?? free.config?.kilo.models ?? []
  return models.filter(model => model.toLowerCase().includes(filter.value))
})
const canReorder = computed(() => !filter.value && !blocked.value && visibleModels.value.length > 1)
const orderHint = computed(() => {
  if (savingOrder.value) return '正在保存四个协议共用的模型顺序…'
  if (orderDraft.value) return free.reloadRequired ? '请刷新配置核对生效顺序。' : '当前顺序尚未保存。'
  if (filter.value) return '清空搜索后可调整优先级。'
  return free.config?.kilo.manualOrder
    ? 'free 从上到下尝试可用模型，四个协议共用此顺序。'
    : 'free 按健康状态选模。拖拽可为四个协议设置优先级。'
})
const modelKey = (model: string) => model

watch(
  () => free.config,
  () => {
    orderDraft.value = null
  }
)

function moveModel(index: number, direction: -1 | 1) {
  if (!canReorder.value) return
  const models = [...visibleModels.value]
  const [model] = models.splice(index, 1)
  models.splice(index + direction, 0, model)
  void saveOrder(models)
}

async function saveOrder(models: string[], automatic = false) {
  if (blocked.value || (!automatic && filter.value)) return
  savingOrder.value = true
  if (!automatic) orderDraft.value = models
  try {
    await update(() => free.setModelOrder(models, automatic), automatic ? '已恢复自动选模' : '模型顺序已同步到四个协议')
  } finally {
    savingOrder.value = false
  }
}
const message = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause))

async function load() {
  loading.value = true
  error.value = ''
  try {
    await free.refresh()
  } catch (cause) {
    error.value = `加载免费分组失败：${message(cause)}`
  } finally {
    loading.value = false
  }
}

async function update(action: () => Promise<void>, success: string) {
  error.value = ''
  try {
    await action()
  } catch (cause) {
    if (cause instanceof ApiError && cause.committed) {
      error.value = `配置已保存，请刷新配置核对生效值。${cause.message}`
    } else if (cause instanceof ApiError && cause.status === 409) {
      error.value = cause.message
    } else if (free.reloadRequired) {
      error.value = `无法确认保存结果，请刷新配置核对。${message(cause)}`
    } else {
      error.value = `更新失败，原配置保留。${message(cause)}`
    }
    return
  }
  const results = await Promise.allSettled(CONVERSATION_PROTOCOLS.map(type => channelStore.refreshChannels(type)))
  if (results.some(result => result.status === 'rejected'))
    error.value = '配置已保存，但渠道列表刷新失败，请刷新页面查看实际状态。'
  else showToast(success, 'success')
}

function setEnabled(value: boolean | null) {
  if (value === null) return
  void update(() => free.setEnabled(value), value ? 'Kilo 已在四个协议下启用' : 'Kilo 已在四个协议下停用')
}
function syncModels() {
  collapsed.value = false
  void update(() => free.syncModels(), '免费模型清单已刷新，可复制下方模型名称到客户端')
}
async function copyModel(model?: string) {
  if (!(await copyText(model ? `free/${model}` : 'free', '模型名称已复制'))) {
    error.value = '复制失败，请手动选择模型名称'
  }
}
onMounted(() => {
  try {
    showGuide.value = localStorage.getItem(guideStorageKey) !== 'done'
  } catch {
    showGuide.value = true
    showToast('无法读取引导状态，请检查浏览器存储权限', 'error')
  }
  if (showGuide.value) collapsed.value = false
  void load()
})
</script>

<style scoped>
@reference "@/styles/index.css";

.free-pool {
  @apply relative [isolation:isolate] overflow-hidden [border-radius:inherit] min-w-0;
}
.free-pool.is-guided {
  box-shadow: inset 0 0 0 2px var(--primary);
}
.free-pool-content {
  @apply relative [z-index:1];
}
.free-pool-header,
.free-pool-title,
.free-pool-actions {
  @apply flex items-center gap-2;
}
.free-pool-header {
  @apply relative justify-between flex-wrap px-3 py-2 border-b border-border/70;
  background: color-mix(in srgb, var(--primary) 5.5%, var(--surface-variant));
}
[data-theme-mode='dark'] .free-pool-header {
  background: color-mix(in srgb, var(--primary) 8%, var(--surface));
}
.free-pool.is-collapsed .free-pool-header {
  @apply border-b-transparent;
}
.free-pool-toggle {
  @apply flex items-center gap-2 flex-1 min-w-0;
}
.free-pool-body {
  @apply px-3 pb-3;
}
.free-pool-header > div {
  @apply relative [z-index:1];
}
.free-pool-title {
  @apply flex-wrap;
}
.free-pool-actions {
  @apply ml-auto;
}
.free-pool-actions .ui-switch {
  @apply [flex:none] ml-1;
}
[data-surface='antique'] .free-pool-header {
  --foreground: #f3e7d2;
  --muted-foreground: #dfcbb0;
  --primary: #ebca96;
  --primary-foreground: #38252c;
  --border: #b48f5680;
  --muted: #ffffff1f;
  --control-surface: color-mix(in srgb, #291a1e 72%, transparent);
  --control-muted-surface: color-mix(in srgb, #291a1e 62%, transparent);
  color: var(--foreground);
  background-color: var(--antique-band, #49373a);
  background-image: var(--paper-grain);
}
[data-surface='antique'] .free-pool-actions :deep(.ui-button[data-variant='outlined']) {
  border-color: color-mix(in srgb, var(--primary) 65%, transparent);
  color: #f7ecd8;
  background-color: color-mix(in srgb, #26181c 74%, transparent);
}
[data-surface='antique'] .free-pool-actions :deep(.ui-button[data-variant='outlined']:hover:not(:disabled)) {
  border-color: var(--primary);
  background-color: color-mix(in srgb, var(--primary) 18%, #26181c);
}
[data-surface='antique'] .free-pool-title h3 {
  color: var(--primary);
}
.free-models {
  @apply p-0 mt-2 list-none max-h-72 overflow-auto border-t border-border/70;
}
.free-model-row {
  @apply flex items-center gap-1 min-h-10 py-0.5;
}
.free-model-handle {
  @apply inline-flex h-9 min-w-9 items-center justify-center gap-0.5 touch-none select-none text-xs tabular-nums text-muted-foreground hover:text-primary;
}
.free-model-row + .free-model-row {
  @apply [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_12%,_transparent)];
}
.free-model-row code {
  @apply flex-1 min-w-0 [overflow-wrap:anywhere] select-text [font-size:0.8125rem];
}
.free-model-row .ui-button {
  @apply shrink-0;
}
@media (max-width: 600px) {
  .free-pool {
    @apply p-3;
  }
}
</style>
