<template>
  <DraftGuard :dirty="dirty" :busy="busy" guard-updates />
  <section class="space-y-4 rounded-xl border border-border bg-card p-4" aria-label="智能搜索与索引">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h2 class="font-semibold">{{ catalogOnly ? '本地向量模型' : '智能搜索与索引' }}</h2>
        <p class="text-sm text-muted-foreground">{{ state?.source ? '当前向量 · ' + state.source.name + ' / ' + state.source.model : '使用本机全文搜索，无需配置模型' }}</p>
      </div>
      <UiButton size="small" variant="outlined" :disabled="busy" @click="reload(true)">刷新</UiButton>
    </div>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <template v-if="state && form">
      <UiAlert v-if="state.warning" type="warning">{{ state.warning }}</UiAlert>
      <div v-if="state.job.stage" role="status" class="space-y-2 rounded-lg bg-muted p-3 text-sm">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span>{{ state.job.stage }} {{ progress }}</span>
          <UiButton v-if="state.job.running" size="small" variant="outlined" :disabled="busy" @click="act('cancel', state.job.id)">取消任务</UiButton>
        </div>
        <progress v-if="state.job.running && state.job.total" class="h-2 w-full accent-primary" :max="state.job.total" :value="state.job.current"></progress>
        <p v-if="state.job.error" class="break-all text-destructive">{{ state.job.error }}</p>
      </div>
      <template v-if="!catalogOnly">
        <div class="grid gap-3 sm:grid-cols-2">
          <UiSelect v-model="provider" label="向量来源" :disabled="blocked" :items="providers" />
          <UiInput v-if="remote" v-model="model" :disabled="blocked" label="向量模型" :list="listId" placeholder="输入模型名或从渠道中选择" />
          <datalist :id="listId"><option v-for="m in remote?.models" :key="m" :value="m"></option></datalist>
          <p v-if="!remote" class="self-end pb-2 text-sm text-muted-foreground">{{ provider === "off" ? "智能搜索仅使用本地全文索引。" : provider === "auto" ? "优先使用已下载的本地模型。未安装时使用全文索引。" : "语义匹配在本机运行。" }}</p>
        </div>
        <UiAlert v-if="remote" type="warning">建索引及后续更新会发送技能、提示词、备忘录和 MCP 摘要等脱敏资料。语义搜索会发送查询。所选渠道可能按量收费。</UiAlert>
        <UiSelect v-model="ranker" label="深度搜索 · 精排渠道" :items="rankers" :disabled="blocked" />
        <UiInput v-if="ranker" v-model="form.model" :disabled="blocked" label="精排模型" :list="rankList" placeholder="使用渠道默认模型" />
        <datalist :id="rankList"><option v-for="m in textChannel?.models" :key="m" :value="m"></option></datalist>
        <div class="flex flex-wrap gap-2">
          <UiButton color="primary" :disabled="blocked" @click="apply('save')">保存并更新索引</UiButton>
          <UiButton variant="outlined" :disabled="blocked || provider === 'off' || (provider === 'auto' && !installed.length)" @click="apply('build')">重建所选向量索引</UiButton>
        </div>
        <div class="space-y-2 border-t border-border pt-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="font-medium">全文索引</h3>
            <UiButton variant="outlined" size="small" :disabled="blocked" @click="act('full')">重建全文索引</UiButton>
          </div>
          <p class="text-sm text-muted-foreground">{{ counts || '打开资料页时自动建立索引' }}</p>
        </div>
        <div class="space-y-2">
          <h3 class="font-medium">向量索引 · {{ state.indexes.length }}</h3>
          <div v-for="idx in state.indexes" :key="idx.key" class="flex flex-wrap items-center gap-2 border-t border-border py-2 text-sm">
            <div class="min-w-0 flex-1 basis-48 break-all">
              <strong>{{ idx.source.name }} / {{ idx.source.model }}</strong>
              <span v-if="idx.source.channel !== 'local'" class="ml-1 text-xs text-muted-foreground">{{ idx.source.channel.slice(-6) }}</span>
              <span v-if="state.active === idx.key" class="ml-2 text-primary">使用中</span>
              <p class="text-xs text-muted-foreground">{{ idx.dimensions || idx.source.dimensions || '未知' }} 维 · {{ idx.count }} 项<span v-if="totalItems > idx.count"> · 待补 {{ totalItems - idx.count }} 项</span> · {{ mb(idx.bytes) }} · {{ new Date(idx.updated).toLocaleString() }}</p>
            </div>
            <UiButton v-if="state.active !== idx.key" size="small" variant="outlined" :disabled="blocked" @click="switchTo(idx.source)">切换</UiButton>
            <UiButton size="small" variant="text" color="error" :disabled="blocked" @click="remove('delete', idx.key, idx.source.name + ' / ' + idx.source.model)">删除索引</UiButton>
          </div>
        </div>
      </template>
      <div class="space-y-3 border-t border-border pt-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="font-semibold">本地模型 · {{ installed.length }} / {{ state.models.length }}</h3>
          <UiSelect v-model="downloadSource" class="min-w-48" aria-label="模型下载源" :items="[{ title: 'Hugging Face', value: 'official' }, { title: 'HF Mirror 镜像', value: 'mirror' }]" />
        </div>
        <p class="text-xs text-muted-foreground">文件大小仅含模型与分词器。首次使用还会从官方源安装共享推理环境。下载保存在服务端，取消后可继续。启用时自动为资料建立索引。</p>
        <article v-for="item in state.models" :key="item.id" class="flex flex-wrap items-center gap-3 border-t border-border py-3">
          <div class="min-w-0 flex-1 basis-52">
            <p class="break-all font-medium">{{ item.id }} <span class="ml-1 text-xs text-primary">{{ item.language }}</span></p>
            <p class="my-1 text-sm">{{ item.description }}</p>
            <p class="text-xs text-muted-foreground">{{ item.dimensions }} 维 · INT8 · {{ mb(item.size) }} · <a :href="'https://huggingface.co/Xenova/' + item.id" target="_blank" rel="noopener" class="underline">模型来源</a></p>
            <code v-if="item.installed" class="text-xs">local/{{ item.id }}</code>
          </div>
          <UiButton v-if="!item.installed" size="small" variant="tonal" color="primary" :disabled="blocked" @click="act('install', item.id)">下载并启用</UiButton>
          <template v-else>
            <span v-if="state.source?.channel === 'local' && state.source.model === item.id" class="text-sm text-primary">使用中</span>
            <UiButton v-else size="small" variant="outlined" :disabled="blocked" @click="enable(item.id)">启用</UiButton>
            <UiButton size="small" color="error" variant="text" :disabled="blocked" @click="remove('uninstall', item.id, item.id)">卸载</UiButton>
          </template>
        </article>
      </div>
    </template>
    <ConfirmDialog v-bind="dialog" />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, useId, watch } from 'vue'
import { searchLibrary, type Preferences, type SearchLibrary, type VectorSource } from '@/shared/services/searchLibrary'
import type { AIChannelOption } from '@/types/settings'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useAuthStore } from '@/shared/stores/auth'

const props = defineProps<{ catalogOnly?: boolean }>()
const { dialog, askConfirm } = useConfirm()
const auth = useAuthStore()
const listId = useId(), rankList = useId()
const state = ref<SearchLibrary>()
const form = ref<Preferences>()
const textChannels = ref<AIChannelOption[]>([])
const error = ref(''), busy = ref(false)
const provider = ref('auto'), model = ref(''), downloadSource = ref('official'), ranker = ref('')
const {dirty, markSaved} = useDraftSnapshot(() => [provider.value, model.value, ranker.value, form.value?.model])
function close(done: () => void) {
  if (busy.value) return
  if (!dirty.value) { done(); return }
  askConfirm({message: '放弃尚未保存的搜索设置？', confirmText: '放弃修改', action: done})
}
defineExpose({close})
const blocked = computed(() => busy.value || state.value?.job.running)
const installed = computed(() => state.value?.models.filter(m => m.installed) ?? [])
const remote = computed(() => state.value?.channels.find(c => 'remote:' + c.id === provider.value))
const providers = computed(() => [
  { value: 'auto', title: '自动 · 优先本地' }, { value: 'off', title: '不用向量' },
  ...installed.value.map(m => ({ value: 'local:' + m.id, title: '本地 / ' + m.id })),
  ...(state.value?.channels ?? []).map(c => ({ value: 'remote:' + c.id, title: '渠道 / ' + c.name + ' · ' + c.id.slice(-6) }))
])
const rankers = computed(() => [{ title: '跟随全局 AI', value: '' }, ...textChannels.value.map(c => ({ title: c.kind + ' / ' + c.name, value: c.kind + '/' + c.id }))])
const textChannel = computed(() => textChannels.value.find(c => c.kind + '/' + c.id === ranker.value))
const totalItems = computed(() => Object.values(state.value?.counts ?? {}).reduce((n, c) => n + c, 0))
const counts = computed(() => Object.entries(state.value?.counts ?? {}).map(([s,n]) => s + ' ' + n + ' 项').join(' · '))
const mb = (n: number) => (n / 1e6).toFixed(2) + ' MB'
const progress = computed(() => {
  const j = state.value?.job
  if (!j?.total || !j.running) return ''
  return j.stage.startsWith('下载') ? mb(j.current) + ' / ' + mb(j.total) : j.current + ' / ' + j.total
})

let timer: ReturnType<typeof setTimeout> | undefined
let disposed = false
const message = (e: unknown) => e instanceof Error ? e.message : String(e)
function reset(v: Preferences) {
  form.value = { ...v }
  provider.value = v.disabled ? 'off' : !v.source ? 'auto' : v.source.channel === 'local' ? 'local:' + v.source.model : 'remote:' + v.source.channel
  model.value = v.source?.requested || v.source?.model || ''
  ranker.value = v.channelId ? v.protocol + "/" + v.channelId : ""
  markSaved()
}
watch(provider, () => { model.value = remote.value?.models[0] ?? '' }, { flush: 'sync' })
watch(ranker, () => { if (form.value && form.value.protocol + '/' + form.value.channelId !== ranker.value) form.value.model = '' }, { flush: 'sync' })
async function reload(force = false) {
  clearTimeout(timer)
  const generation = auth.generation
  try {
    const value = await searchLibrary.status()
    if (disposed || auth.generation !== generation) return
    error.value = ""
    state.value = value
    if (force || !form.value || (!dirty.value && form.value.revision !== value.settings.revision)) reset(value.settings)
    if (value.job.running) timer = setTimeout(() => void reload(), 900)
  } catch (e) { if (!disposed && auth.generation === generation) error.value = message(e) }
}
async function act(action: string, id = '', settings = state.value?.settings) {
  if (busy.value || !settings) return
  if (dirty.value && settings === state.value?.settings && action !== 'cancel') {
    error.value = '请先保存搜索设置或刷新以放弃修改'
    return
  }
  busy.value = true
  error.value = ''
  const generation = auth.generation
  try {
    await searchLibrary.action(action, settings, id, downloadSource.value === 'mirror')
    if (generation !== auth.generation || disposed) return
    await reload(action !== 'cancel')
  } catch (e) { if (generation === auth.generation && !disposed) error.value = message(e) }
  finally { busy.value = false }
}
function apply(action: string) {
  if (!form.value) return
  if (ranker.value && !textChannel.value) { error.value = "精排渠道不可用，请重新选择"; return }
  const draft = { ...form.value, disabled: provider.value === 'off', channelId: textChannel.value?.id ?? '', protocol: textChannel.value?.kind ?? '' }
  const local = installed.value.find(m => 'local:' + m.id === provider.value)
  if (remote.value) {
    draft.source = { channel: remote.value.id, name: remote.value.name, model: model.value, dimensions: remote.value.dimensions, revision: '' }
  } else if (local) {
    draft.source = { channel: 'local', name: '本地', model: local.id, dimensions: local.dimensions, revision: local.revision }
  } else if (provider.value === 'auto' || provider.value === 'off') draft.source = null
  else { error.value = '所选渠道不可用，请重新选择'; return }
  void act(action, '', draft)
}
function switchTo(source: VectorSource) {
  if (dirty.value) { error.value = '请先保存搜索设置或刷新以放弃修改'; return }
  if (state.value) void act('save', '', { ...state.value.settings, disabled: false, source })
}
function enable(id: string) {
  const m = installed.value.find(item => item.id === id)
  if (m) switchTo({ channel: 'local', name: '本地', model: id, dimensions: m.dimensions, revision: m.revision })
}
function remove(action: string, id: string, name: string) {
  askConfirm({ message: action === 'delete' ? '删除 ' + name + ' 的向量索引？原始资料、全文索引和模型会保留。' : '卸载 ' + name + '？已有向量索引会保留。', confirmText: action === 'delete' ? '删除索引' : '卸载', action: () => act(action, id) })
}
watch(() => auth.generation, () => { clearTimeout(timer); state.value = undefined; form.value = undefined; textChannels.value = []; markSaved() })
onMounted(async () => {
  await reload(true)
  if (!props.catalogOnly && !disposed) {
    const generation = auth.generation
    try { const channels = await searchLibrary.channels(); if (!disposed && generation === auth.generation) textChannels.value = channels }
    catch (e) { error.value = message(e) }
  }
})
onScopeDispose(() => { disposed = true; clearTimeout(timer) })
</script>
