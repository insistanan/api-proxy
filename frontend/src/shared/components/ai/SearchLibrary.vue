<template>
  <section
    class="min-w-0 space-y-3 text-sm"
    :class="{ 'rounded-card border border-border bg-card p-3': !embedded }"
    aria-label="智能搜索与索引"
  >
    <DraftGuard :dirty="dirty" :busy="busy" guard-updates />
    <div class="flex flex-wrap items-center gap-2">
      <h2 v-if="!embedded" class="font-semibold">{{ catalogOnly ? '本地向量模型' : '智能搜索与索引' }}</h2>
      <div
        v-if="!catalogOnly"
        role="group"
        aria-label="搜索设置分区"
        class="flex flex-wrap gap-1 rounded-control bg-muted/60 p-1"
      >
        <UiButton
          size="small"
          variant="text"
          :active="!modelsOpen"
          :aria-pressed="!modelsOpen"
          @click="modelsOpen = false"
          >搜索与索引</UiButton
        >
        <UiButton
          size="small"
          variant="text"
          :active="modelsOpen"
          :aria-pressed="modelsOpen"
          @click="modelsOpen = true"
        >
          本地模型
          <span v-if="state" class="text-xs tabular-nums">{{ installed.length }}/{{ state.models.length }}</span>
        </UiButton>
      </div>
      <span v-if="dirty" class="text-xs text-muted-foreground">有未保存的修改</span>
      <div class="ml-auto flex items-center gap-2">
        <span
          v-if="state && !state.job.running && !state.job.error"
          role="status"
          class="text-xs text-muted-foreground"
          >{{ state.job.stage }}</span
        >
        <UiButton
          size="small"
          variant="text"
          prepend-icon="mdi-refresh"
          :disabled="busy"
          @click="close(() => reload(true))"
          >刷新</UiButton
        >
      </div>
    </div>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <p v-if="!state && !error" role="status" class="text-muted-foreground">正在读取搜索设置…</p>
    <template v-if="state && form">
      <UiAlert v-if="state.warning" type="warning">{{ state.warning }}</UiAlert>
      <SearchJob
        v-if="(state.job.running || state.job.error) && !inlineModel"
        :job="state.job"
        :busy="busy"
        @cancel="act('cancel', $event)"
      />
      <template v-if="!modelsOpen">
        <div class="grid gap-3 sm:grid-cols-2">
          <div class="min-w-0 space-y-2">
            <UiSelect
              :model-value="provider"
              label="智能搜索 · 向量来源"
              :disabled="blocked"
              :items="providers"
              @update:model-value="onProviderChange"
            />
            <UiInput
              v-if="remote"
              v-model="model"
              :disabled="blocked"
              label="向量模型"
              :list="listId"
              placeholder="输入或选择模型"
            />
            <datalist :id="listId"><option v-for="m in remote?.models" :key="m" :value="m"></option></datalist>
            <p v-if="!remote" class="text-xs text-muted-foreground">{{ sourceHint }}</p>
          </div>
          <div class="min-w-0 space-y-2">
            <UiSelect
              :model-value="ranker"
              label="智能搜索 · AI 模型渠道"
              :items="rankers"
              :disabled="blocked"
              @update:model-value="onRankerChange"
            />
            <UiInput
              v-if="ranker"
              v-model="form.model"
              :disabled="blocked"
              label="AI 模型"
              :list="rankList"
              placeholder="使用渠道默认模型"
            />
            <datalist :id="rankList"><option v-for="m in textChannel?.models" :key="m" :value="m"></option></datalist>
            <p v-if="!ranker" class="text-xs text-muted-foreground">
              初筛与向量结果不满 10 条时，使用全局 AI 按意图补充。
            </p>
          </div>
        </div>
        <UiAlert v-if="remote" type="warning"
          >建索引及后续更新会发送技能、提示词、备忘录和 MCP
          摘要等脱敏资料。语义搜索会发送查询，渠道可能按量收费。</UiAlert
        >
        <div class="flex flex-wrap items-center gap-2">
          <UiButton size="small" color="primary" :disabled="blocked" @click="apply('save')">保存并更新索引</UiButton>
          <UiButton
            size="small"
            variant="outlined"
            :disabled="blocked || provider === 'off' || (provider === 'auto' && !installed.length)"
            @click="apply('build')"
            >重建所选向量索引</UiButton
          >
        </div>
        <div class="flex flex-wrap items-center gap-2 border-y border-border py-2">
          <h3 class="font-semibold">全文索引</h3>
          <span class="min-w-0 flex-1 basis-48 text-xs text-muted-foreground">{{
            counts || '打开资料页时自动建立索引'
          }}</span>
          <UiButton size="small" variant="outlined" :disabled="blocked" @click="act('full')">重建全文索引</UiButton>
        </div>
        <div>
          <div class="flex flex-wrap items-baseline gap-2">
            <h3 class="font-semibold">向量索引 · {{ state.indexes.length }}</h3>
            <span class="min-w-0 text-xs text-muted-foreground [overflow-wrap:anywhere]">{{ currentSource }}</span>
          </div>
          <div
            v-for="idx in state.indexes"
            :key="idx.key"
            class="flex flex-wrap items-center gap-2 border-b border-border/60 py-2 last:border-0"
          >
            <div class="min-w-0 flex-1 basis-52 [overflow-wrap:anywhere]">
              <strong class="font-medium">{{ idx.source.name }} / {{ idx.source.model }}</strong>
              <span v-if="idx.source.channel !== 'local'" class="ml-1 text-xs text-muted-foreground">{{
                idx.source.channel.slice(-6)
              }}</span>
              <span
                v-if="state.active === idx.key"
                class="ml-2 rounded-badge bg-primary/10 px-2 py-0.5 text-xs text-primary"
                >使用中</span
              >
              <p class="mt-1 text-xs text-muted-foreground">
                {{ idx.dimensions || idx.source.dimensions || '未知' }} 维 · {{ idx.count }} 项<span
                  v-if="totalItems > idx.count"
                >
                  · 待补 {{ totalItems - idx.count }} 项</span
                >
                · {{ formatBytes(idx.bytes) }} · {{ formatDateTime(idx.updated) }}
              </p>
            </div>
            <div class="ml-auto flex items-center gap-1">
              <UiButton
                v-if="state.active !== idx.key"
                size="small"
                variant="outlined"
                :disabled="blocked"
                @click="switchTo(idx.source)"
                >切换</UiButton
              >
              <UiButton
                size="small"
                variant="text"
                color="error"
                :disabled="blocked"
                @click="remove('delete', idx.key, idx.source.name + ' / ' + idx.source.model)"
                >删除索引</UiButton
              >
            </div>
          </div>
        </div>
      </template>
      <template v-else>
        <div class="flex flex-wrap items-center gap-2">
          <div class="min-w-0 flex-1 basis-52 space-y-1 text-xs text-muted-foreground">
            <p v-if="catalogOnly" class="[overflow-wrap:anywhere]">
              已安装 {{ installed.length }}/{{ state.models.length }} · {{ currentSource }}
            </p>
            <p>首次安装会从官方源下载共享推理环境。模型文件支持续传，启用后自动更新索引。</p>
          </div>
          <UiSelect
            v-model="downloadSource"
            class="w-44 max-w-full"
            aria-label="模型下载源"
            :disabled="blocked"
            :items="downloadSources"
          />
        </div>
        <div class="divide-y divide-border border-y border-border">
          <article v-for="item in state.models" :key="item.id" class="space-y-2 py-2.5">
            <div class="flex flex-wrap items-center gap-2">
              <div class="min-w-0 flex-1 basis-56 space-y-1">
                <div class="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                  <a
                    :href="'https://huggingface.co/Xenova/' + item.id"
                    target="_blank"
                    rel="noopener"
                    :aria-label="item.id + ' 模型来源'"
                    class="font-semibold underline decoration-muted-foreground/50 underline-offset-4 [overflow-wrap:anywhere]"
                    >{{ item.id }}</a
                  >
                  <span class="text-xs text-primary">{{ item.language }}</span>
                  <span class="text-xs text-muted-foreground">{{ item.description }}</span>
                </div>
                <p class="text-xs text-muted-foreground [overflow-wrap:anywhere]">
                  {{ item.dimensions }} 维 · INT8 · {{ formatBytes(item.size) }}
                  <code v-if="item.installed" class="ml-1 select-all">local/{{ item.id }}</code>
                </p>
              </div>
              <div
                v-if="inlineModel !== item.id || !state.job.running"
                class="ml-auto flex flex-wrap items-center gap-2"
              >
                <template v-if="item.installed">
                  <span v-if="isActive(item.id)" class="rounded-badge bg-primary/10 px-2 py-1 text-xs text-primary"
                    >使用中</span
                  >
                  <UiButton v-else size="small" variant="outlined" :disabled="blocked" @click="enable(item.id)"
                    >启用</UiButton
                  >
                  <UiButton
                    size="small"
                    color="error"
                    variant="text"
                    :disabled="blocked"
                    @click="remove('uninstall', item.id, item.id)"
                    >卸载</UiButton
                  >
                </template>
                <template v-else>
                  <UiButton
                    size="small"
                    variant="tonal"
                    color="primary"
                    :disabled="blocked"
                    @click="act('install', item.id)"
                    >{{ item.partial ? '继续安装' : '下载并启用' }}</UiButton
                  >
                  <UiButton
                    v-if="item.partial"
                    size="small"
                    color="error"
                    variant="text"
                    :disabled="blocked"
                    @click="remove('partial', item.id, item.id)"
                    >清除文件</UiButton
                  >
                </template>
              </div>
            </div>
            <SearchJob v-if="inlineModel === item.id" :job="state.job" :busy="busy" @cancel="act('cancel', $event)" />
          </article>
        </div>
        <details @toggle="toggleStorage">
          <summary class="cursor-pointer py-1 font-medium">存储与清理</summary>
          <p class="py-2 text-xs text-muted-foreground">
            服务端目录 <code class="select-all [overflow-wrap:anywhere]">{{ state.modelRoot }}</code>
          </p>
          <UiAlert v-if="storageError" type="error">{{ storageError }}</UiAlert>
          <div v-else class="flex flex-wrap items-center gap-2">
            <span class="text-xs"
              >共享推理环境 ·
              {{
                state.job.running ? '任务结束后统计' : runtimeBytes == null ? '正在统计…' : formatBytes(runtimeBytes)
              }}</span
            >
            <span v-if="installed.length" class="text-xs text-muted-foreground">卸载全部本地模型后可清理</span>
            <UiButton
              v-else-if="runtimeBytes"
              size="small"
              variant="text"
              color="error"
              :disabled="blocked"
              @click="cleanRuntime"
              >清理运行环境</UiButton
            >
          </div>
        </details>
      </template>
    </template>
    <ConfirmDialog v-bind="dialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, useId, watch } from 'vue'
import { searchLibrary, type Preferences, type SearchLibrary, type VectorSource } from '@/shared/services/searchLibrary'
import { apiErrorText } from '@/shared/services/http'
import { formatBytes } from '@/shared/utils/format'
import { formatDateTime } from '@/shared/utils/datetime'
import type { AIChannelOption } from '@/types/settings'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import SearchJob from '@/shared/components/ai/SearchJob.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useAuthStore } from '@/shared/stores/auth'

const props = defineProps<{ catalogOnly?: boolean; embedded?: boolean }>()
const { dialog, askConfirm, cancelConfirm } = useConfirm()
const auth = useAuthStore()
const listId = useId(),
  rankList = useId()
const state = ref<SearchLibrary>()
const form = ref<Preferences>()
const textChannels = ref<AIChannelOption[]>([])
const modelsOpen = ref(!!props.catalogOnly)
const error = ref(''),
  busy = ref(false)
const provider = ref('auto'),
  model = ref(''),
  downloadSource = ref('official'),
  ranker = ref('')
const downloadSources = [
  { title: 'Hugging Face', value: 'official' },
  { title: 'HF Mirror 镜像', value: 'mirror' }
]
const { dirty, markSaved } = useDraftSnapshot(() => [provider.value, model.value, ranker.value, form.value?.model])
function close(done: () => void) {
  if (busy.value) return
  if (!dirty.value) {
    done()
    return
  }
  askConfirm({ message: '放弃尚未保存的搜索设置？', confirmText: '放弃修改', action: done })
}
defineExpose({ close })
const blocked = computed(() => busy.value || !!state.value?.job.running)
const installed = computed(() => state.value?.models.filter(m => m.installed) ?? [])
const remote = computed(() => state.value?.channels.find(c => 'remote:' + c.id === provider.value))
const providers = computed(() => [
  { value: 'auto', title: '自动 · 优先本地' },
  { value: 'off', title: '不用向量' },
  ...installed.value.map(m => ({ value: 'local:' + m.id, title: '本地 / ' + m.id })),
  ...(state.value?.channels ?? []).map(c => ({
    value: 'remote:' + c.id,
    title: '渠道 / ' + c.name + ' · ' + c.id.slice(-6)
  }))
])
const rankers = computed(() => [
  { title: '跟随全局 AI', value: '' },
  ...textChannels.value.map(c => ({ title: c.kind + ' / ' + c.name, value: c.kind + '/' + c.id }))
])
const textChannel = computed(() => textChannels.value.find(c => c.kind + '/' + c.id === ranker.value))
const totalItems = computed(() => Object.values(state.value?.counts ?? {}).reduce((n, c) => n + c, 0))
const counts = computed(() =>
  Object.entries(state.value?.counts ?? {})
    .map(([s, n]) => s + ' ' + n + ' 项')
    .join(' · ')
)
const currentSource = computed(() => {
  const src = state.value?.source
  return src ? `当前使用 ${src.name} / ${src.model}` : '当前仅使用全文索引'
})
const sourceHint = computed(() => {
  if (provider.value === 'off') return '仅搜索本机全文索引。'
  if (provider.value === 'auto') return '优先使用本地模型，未安装时使用全文索引。'
  return '在网关本机匹配语义。'
})
const inlineModel = computed(() => {
  const job = state.value?.job
  return modelsOpen.value && job && (job.running || job.error) && state.value?.models.some(m => m.id === job.model)
    ? job.model
    : undefined
})
function isActive(id: string) {
  return state.value?.source?.channel === 'local' && state.value.source.model === id
}

const storageOpen = ref(false),
  storageError = ref('')
const runtimeBytes = ref<number>()
function toggleStorage(event: Event) {
  storageOpen.value = (event.currentTarget as HTMLDetailsElement).open
}
watch(modelsOpen, () => {
  storageOpen.value = false
})
watch([storageOpen, () => state.value?.job], async ([open, job], _, onCleanup) => {
  runtimeBytes.value = undefined
  storageError.value = ''
  if (!open || !job || job.running) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  try {
    const storage = await searchLibrary.storage(request.signal)
    if (!request.signal.aborted) runtimeBytes.value = storage.runtimeBytes
  } catch (e) {
    if (!request.signal.aborted) storageError.value = '读取共享环境大小失败，' + apiErrorText(e)
  }
})

let timer: ReturnType<typeof setTimeout> | undefined
let disposed = false,
  sequence = 0
function reset(v: Preferences) {
  form.value = { ...v }
  provider.value = v.disabled
    ? 'off'
    : !v.source
      ? 'auto'
      : v.source.channel === 'local'
        ? 'local:' + v.source.model
        : 'remote:' + v.source.channel
  model.value = v.source?.requested || v.source?.model || ''
  ranker.value = v.channelId ? v.protocol + '/' + v.channelId : ''
  markSaved()
}
function onProviderChange(value?: string) {
  provider.value = value ?? ''
  model.value = remote.value?.models[0] ?? ''
}
function onRankerChange(value?: string) {
  ranker.value = value ?? ''
  if (form.value && form.value.protocol + '/' + form.value.channelId !== ranker.value) form.value.model = ''
}
async function reload(force = false, accepted = false) {
  clearTimeout(timer)
  const request = ++sequence
  try {
    const value = await searchLibrary.status()
    if (disposed || request !== sequence) return
    error.value = ''
    state.value = value
    if (force || !form.value || (!dirty.value && form.value.revision !== value.settings.revision)) reset(value.settings)
    if (value.job.running) timer = setTimeout(() => void reload(), 900)
  } catch (e) {
    if (disposed || request !== sequence) return
    error.value = (accepted ? '操作已受理，刷新失败，请刷新核对状态。' : '读取搜索状态失败，') + apiErrorText(e)
  }
}
async function act(action: string, id = '', settings = state.value?.settings) {
  if (busy.value || !settings || !state.value) return
  if (dirty.value && settings === state.value.settings && action !== 'cancel') {
    error.value = '请先保存搜索设置或刷新以放弃修改'
    return
  }
  busy.value = true
  error.value = ''
  const generation = auth.generation
  try {
    const job = await searchLibrary.action(action, settings, id, downloadSource.value === 'mirror')
    if (generation !== auth.generation || disposed) return
    state.value.job = job
    if (action === 'save' || action === 'build') markSaved()
    await reload(action !== 'cancel', true)
  } catch (e) {
    if (generation === auth.generation && !disposed) error.value = apiErrorText(e)
  } finally {
    busy.value = false
  }
}
function apply(action: string) {
  if (!form.value) return
  if (ranker.value && !textChannel.value) {
    error.value = 'AI 渠道不可用，请重新选择'
    return
  }
  const draft = {
    ...form.value,
    disabled: provider.value === 'off',
    channelId: textChannel.value?.id ?? '',
    protocol: textChannel.value?.kind ?? ''
  }
  const local = installed.value.find(m => 'local:' + m.id === provider.value)
  if (remote.value) {
    draft.source = {
      channel: remote.value.id,
      name: remote.value.name,
      model: model.value,
      dimensions: remote.value.dimensions,
      revision: ''
    }
  } else if (local) {
    draft.source = {
      channel: 'local',
      name: '本地',
      model: local.id,
      dimensions: local.dimensions,
      revision: local.revision
    }
  } else if (provider.value === 'auto' || provider.value === 'off') draft.source = null
  else {
    error.value = '所选渠道不可用，请重新选择'
    return
  }
  void act(action, '', draft)
}
function switchTo(source: VectorSource) {
  if (dirty.value) {
    error.value = '请先保存搜索设置或刷新以放弃修改'
    return
  }
  if (state.value) void act('save', '', { ...state.value.settings, disabled: false, source })
}
function enable(id: string) {
  const m = installed.value.find(item => item.id === id)
  if (m) switchTo({ channel: 'local', name: '本地', model: id, dimensions: m.dimensions, revision: m.revision })
}
function remove(action: 'delete' | 'uninstall' | 'partial', id: string, name: string) {
  const active = action === 'delete' ? state.value?.active === id : isActive(id)
  const detail = {
    delete: `删除 ${name} 的向量索引？原始资料、全文索引和模型会保留。`,
    uninstall: `卸载 ${name}？已有向量索引和共享推理环境会保留。`,
    partial: `清除 ${name} 已下载的文件？下次安装将重新下载。`
  }
  askConfirm({
    message: detail[action] + (active ? '此操作会关闭当前向量搜索。' : ''),
    confirmText: { delete: '删除索引', uninstall: '卸载', partial: '清除文件' }[action],
    action: () => act(action, id)
  })
}
function cleanRuntime() {
  askConfirm({
    message: '清理共享 Python 环境、推理依赖和下载缓存？模型文件与索引会保留。下次安装本地模型时需重新下载运行环境。',
    confirmText: '清理运行环境',
    action: () => act('clean-runtime')
  })
}
watch(
  () => auth.generation,
  () => {
    sequence++
    clearTimeout(timer)
    cancelConfirm()
    state.value = undefined
    form.value = undefined
    textChannels.value = []
    error.value = ''
    storageOpen.value = false
    markSaved()
  },
  { flush: 'sync' }
)
onMounted(async () => {
  const generation = auth.generation
  await reload(true)
  if (props.catalogOnly || disposed || generation !== auth.generation) return
  try {
    const channels = await searchLibrary.channels()
    if (!disposed && generation === auth.generation) textChannels.value = channels
  } catch (e) {
    if (!disposed && generation === auth.generation) error.value = apiErrorText(e)
  }
})
onScopeDispose(() => {
  disposed = true
  clearTimeout(timer)
})
</script>
