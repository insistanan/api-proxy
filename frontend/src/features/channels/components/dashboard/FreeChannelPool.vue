<template>
  <div class="free-pool" :class="{ 'is-collapsed': collapsed }">
    <div class="free-pool-content">
      <header class="free-pool-header">
        <slot name="activity"></slot>
        <button type="button" class="free-pool-toggle" :aria-expanded="!collapsed" @click="collapsed = !collapsed">
          <UiIcon size="18">{{ collapsed ? 'mdi-chevron-right' : 'mdi-chevron-down' }}</UiIcon>
          <div class="min-w-0 text-start">
            <div class="free-pool-title">
              <h3 class="text-sm font-semibold">免费分组</h3>
              <UiBadge size="x-small" variant="tonal">Kilo</UiBadge>
              <span v-if="free.config" class="text-xs text-muted-foreground">{{ free.config.kilo.models.length }} 个模型</span>
              <slot name="summary"></slot>
            </div>
            <div class="flex items-center text-xs text-muted-foreground">
              自动选择：<code>free</code>
              <UiButton icon="mdi-content-copy" size="x-small" variant="text" aria-label="复制免费分组 free" @click.stop="copyModel()" />
            </div>
          </div>
        </button>
        <div class="free-pool-actions">
          <UiButton size="small" variant="outlined" prepend-icon="mdi-refresh" :disabled="loading || !free.config" :loading="free.busy" @click="syncModels">同步模型</UiButton>
          <UiSwitch
            :model-value="free.config?.kilo.enabled ?? false" label="启用"
            color="primary" hide-details density="compact" inset
            :disabled="!free.config || free.busy || loading" :loading="free.busy || loading"
            @update:model-value="setEnabled"
          />
        </div>
      </header>
      <div v-if="!collapsed" class="free-pool-body">
        <UiAlert v-if="error" type="error" variant="tonal" density="compact" class="mt-3" role="alert">
          {{ error }}
          <template #append><UiButton size="small" variant="outlined" :loading="loading" :disabled="free.busy" @click="load">刷新配置</UiButton></template>
        </UiAlert>
        <template v-if="free.config">
          <UiInput v-if="free.config.kilo.models.length > 5" v-model="search" label="搜索免费模型" prepend-inner-icon="mdi-magnify" density="compact" hide-details clearable class="mt-3" />
          <ul class="free-models" aria-label="免费模型调用名称">
            <li v-for="model in visibleModels" :key="model">
              <code>{{ `free/${model}` }}</code>
              <UiButton icon="mdi-content-copy" size="x-small" variant="text" :aria-label="`复制 free/${model}`" @click="copyModel(model)" />
            </li>
          </ul>
          <p v-if="!visibleModels.length" class="text-xs text-muted-foreground py-2">没有匹配的模型。</p>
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
import { computed, onMounted, ref } from 'vue'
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
const error = ref('')
const search = ref<string | null>('')
const visibleModels = computed(() => (free.config?.kilo.models ?? []).filter(model => model.toLowerCase().includes((search.value ?? '').trim().toLowerCase())))
const message = (cause: unknown) => cause instanceof Error ? cause.message : String(cause)

async function load() {
  loading.value = true
  error.value = ''
  try { await free.refresh() } catch (cause) { error.value = `加载免费分组失败：${message(cause)}` }
  finally { loading.value = false }
}

async function update(action: () => Promise<void>, success: string) {
  error.value = ''
  try {
    await action()
  } catch (cause) {
    error.value = cause instanceof ApiError && cause.committed
      ? `配置已保存，但后续处理失败，请刷新查看实际状态：${cause.message}`
      : `更新失败，原配置保留：${message(cause)}`
    return
  }
  const results = await Promise.allSettled(CONVERSATION_PROTOCOLS.map(type => channelStore.refreshChannels(type)))
  if (results.some(result => result.status === 'rejected')) error.value = '配置已保存，但渠道列表刷新失败，请刷新页面查看实际状态。'
  else showToast(success, 'success')
}

function setEnabled(value: boolean | null) {
  if (value === null) return
  void update(() => free.setEnabled(value), value ? 'Kilo 已在四个协议下启用' : 'Kilo 已在四个协议下停用')
}
function syncModels() { void update(() => free.syncModels(), '免费模型清单已同步') }
async function copyModel(model?: string) {
  if (!await copyText(model ? `free/${model}` : 'free', '模型名称已复制')) {
    error.value = '复制失败，请手动选择模型名称'
  }
}
onMounted(() => void load())
</script>

<style scoped>
@reference "@/styles/index.css";

.free-pool { @apply relative [isolation:isolate] overflow-hidden [border-radius:inherit] min-w-0; }
.free-pool-content { @apply relative [z-index:1]; }
.free-pool-header, .free-pool-title, .free-pool-actions { @apply flex items-center gap-2; }
.free-pool-header {
  @apply relative justify-between flex-wrap px-3 py-2 border-b border-border/70;
  background: color-mix(in srgb, var(--primary) 5.5%, var(--surface-variant));
}
[data-theme-mode='dark'] .free-pool-header {
  background: color-mix(in srgb, var(--primary) 8%, var(--surface));
}
.free-pool.is-collapsed .free-pool-header { @apply border-b-transparent; }
.free-pool-toggle { @apply flex items-center gap-2 flex-1 min-w-0; }
.free-pool-body { @apply px-3 pb-3; }
.free-pool-header > div { @apply relative [z-index:1]; }
.free-pool-title { @apply flex-wrap; }
.free-pool-actions { @apply ml-auto; }
.free-pool-actions .ui-switch { @apply [flex:none] ml-1; }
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
[data-surface='antique'] .free-pool-title h3 { color: var(--primary); }
.free-models { @apply p-0 mt-2 [list-style:none] max-h-39.5 overflow-auto [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)]; }
.free-models li { @apply flex items-center justify-between gap-2 min-h-7.5 py-0.5; }
.free-models li + li { @apply [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_12%,_transparent)]; }
.free-models code { @apply [overflow-wrap:anywhere] [user-select:text] [font-size:0.8125rem]; }
.free-models .ui-button { @apply shrink-0; }
@media (max-width: 600px) {
  .free-pool { @apply p-3; }
}
</style>
