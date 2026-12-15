<template>
  <div class="min-w-0 space-y-4">
    <UiCheckbox
      v-if="allowAuto"
      :model-value="automatic"
      label="自动选择渠道"
      :disabled="disabled"
      hide-details
      @update:model-value="selectAutomatic"
    />
    <div v-if="!automatic" class="space-y-4">
      <div class="space-y-2">
        <p class="text-xs font-medium text-muted-foreground">1 · 选择协议</p>
        <div role="group" aria-label="协议" class="flex flex-wrap gap-2">
          <UiButton
            v-for="item in protocols"
            :key="item.value"
            :variant="protocol === item.value ? 'tonal' : 'outlined'"
            size="small"
            :aria-pressed="protocol === item.value"
            :disabled="disabled || loading"
            @click="selectProtocol(item.value)"
            >{{ item.title }}</UiButton
          >
        </div>
        <p v-if="loading" class="text-xs text-muted-foreground">正在加载可用渠道…</p>
        <p v-else-if="!protocols.length" class="text-xs text-muted-foreground">暂无启用渠道，请先在渠道管理中启用。</p>
        <p v-else class="text-xs text-muted-foreground">只列出启用渠道；暂停、备选和停用渠道不参与选择。</p>
      </div>
      <div v-if="protocol" class="grid min-w-0 gap-4 sm:grid-cols-2">
        <div class="space-y-2">
          <p class="text-xs font-medium text-muted-foreground">2 · 选择分组</p>
          <UiSelect
            v-model:menu="poolMenu"
            searchable
            :model-value="pool"
            :items="poolItems"
            label="分组"
            :clearable="allowScope"
            :placeholder="allowScope ? '按模型自动匹配分组' : '请选择分组'"
            :disabled="disabled || loading"
            @update:model-value="selectPool"
          />
          <p v-if="allowScope" class="text-xs text-muted-foreground">留空按模型匹配；指定后只使用该组。</p>
        </div>
        <div class="space-y-2">
          <p class="text-xs font-medium text-muted-foreground">
            3 · {{ allowScope ? '固定渠道（可选）' : '选择渠道' }}
          </p>
          <UiSelect
            v-if="pool"
            v-model:menu="channelMenu"
            searchable
            :model-value="channel"
            :items="channels"
            item-title="name"
            item-value="id"
            :label="label"
            :placeholder="allowScope ? '组内自动选择' : '请选择渠道'"
            :disabled="disabled || loading"
            :loading="loading"
            clearable
            @update:model-value="selectChannel"
          />
          <p v-else class="py-2 text-xs text-muted-foreground">选择分组后，再选择组内渠道。</p>
          <p v-if="pool && allowScope" class="text-xs text-muted-foreground">
            {{ channels.length }} 个启用渠道。留空按组内优先级选择；固定后不换渠。
          </p>
        </div>
      </div>
    </div>
    <p class="rounded-md bg-muted/50 px-3 py-2 text-xs leading-5 text-muted-foreground break-words" role="status">
      当前范围：{{ routeSummary }}
    </p>
    <p v-if="selectionError || error" role="alert" class="text-xs text-destructive">{{ selectionError || error }}</p>
    <UiSelect
      v-if="showModel"
      searchable
      creatable
      :model-value="pickerModel"
      :items="modelOptions"
      :return-object="false"
      :label="modelLabel"
      hint="可按模型名、协议、分组或渠道名搜索。"
      :disabled="disabled || (!allowScope && !selected && !automatic)"
      clearable
      @update:model-value="selectModel"
    >
      <template #item="{ item }">
        <span class="block font-medium">{{ item.title }}</span>
        <span class="mt-0.5 block whitespace-pre-line text-xs leading-5 text-muted-foreground">{{
          item.subtitle
        }}</span>
      </template>
    </UiSelect>
  </div>
</template>

<script setup lang="ts">
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { computed, ref, watch } from 'vue'
import type { ChannelSelectionOption } from '@/types/channel-selection'

const props = withDefaults(
  defineProps<{
    options: ChannelSelectionOption[]
    disabled?: boolean
    loading?: boolean
    error?: string
    label?: string
    showModel?: boolean
    modelLabel?: string
    allowAuto?: boolean
    allowScope?: boolean
  }>(),
  { label: '渠道', modelLabel: '模型', error: '' }
)
const emit = defineEmits<{
  select: [value: string]
  selection: [channel: string, model: string]
  menu: [value: boolean]
  valid: [value: boolean]
}>()
const channel = defineModel<string>({ default: '' })
const model = defineModel<string>('selectedModel', { default: '' })
const protocol = defineModel<string>('selectedProtocol', { default: '' })
const pool = defineModel<string>('selectedPool', { default: '' })
const automatic = ref(!!props.allowAuto && !channel.value && !(props.allowScope && protocol.value))
const poolMenu = ref(false)
const channelMenu = ref(false)
function closeMenus() {
  poolMenu.value = channelMenu.value = false
}
defineExpose({ closeMenus })
watch([poolMenu, channelMenu], values => emit('menu', values.some(Boolean)))
const poolId = (item: ChannelSelectionOption) => item.poolId || 'default'
const protocolTitles: Record<string, string> = {
  messages: 'Messages',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini',
  images: 'Images',
  embeddings: 'Embeddings',
  decisions: 'Decisions'
}
const eligible = computed(() => props.options.filter(item => !item.status || item.status === 'active'))
const protocols = computed(() =>
  [...new Set(eligible.value.map(item => item.kind))].map(value => ({ value, title: protocolTitles[value] ?? value }))
)
const pools = computed(() => [
  ...new Map(
    eligible.value
      .filter(item => item.kind === protocol.value)
      .map(item => [
        poolId(item),
        { value: poolId(item), title: item.poolName || (poolId(item) === 'default' ? '兜底分组' : poolId(item)) }
      ])
  ).values()
])
const poolItems = computed(() =>
  props.allowScope ? [{ value: '', title: '自动匹配分组' }, ...pools.value] : pools.value
)
const channels = computed(() =>
  eligible.value.filter(item => item.kind === protocol.value && !!pool.value && poolId(item) === pool.value)
)
const selected = computed(() =>
  eligible.value.find(item => item.id === channel.value && (!props.allowScope || item.kind === protocol.value))
)
const modelChannels = computed(() =>
  selected.value
    ? [selected.value]
    : props.allowScope
      ? eligible.value.filter(
          item => automatic.value || (item.kind === protocol.value && (!pool.value || poolId(item) === pool.value))
        )
      : []
)
const modelOptions = computed(() =>
  modelChannels.value.flatMap(item => {
    const group = item.poolName || (poolId(item) === 'default' ? '兜底分组' : poolId(item))
    const source = `${protocolTitles[item.kind] ?? item.kind} · ${group} · ${item.name}`
    return [...new Set(item.models ?? [])].map(name => ({
      title: name,
      value: props.allowScope ? JSON.stringify([item.kind, item.id, name]) : name,
      subtitle: source,
      model: name,
      channel: item
    }))
  })
)
const pickerModel = computed(
  () =>
    modelOptions.value.find(
      item => item.model === model.value && item.channel.id === channel.value && item.channel.kind === protocol.value
    )?.value ?? model.value
)
const routeSummary = computed(() =>
  automatic.value
    ? '自动选择协议、分组与渠道'
    : [
        protocolTitles[protocol.value] || '待选协议',
        pool.value ? pools.value.find(item => item.value === pool.value)?.title || '分组已失效' : '按模型匹配分组',
        channel.value ? selected.value?.name || '渠道已失效' : '自动选择渠道'
      ].join(' → ')
)
const selectionError = computed(() => {
  if (props.loading) return ''
  if (channel.value && (!selected.value || (props.allowScope && pool.value && poolId(selected.value) !== pool.value)))
    return '已选渠道当前不可用，请重新选择'
  if (props.allowScope && !automatic.value) {
    if (!protocol.value || !protocols.value.some(item => item.value === protocol.value))
      return '请选择可用协议，或勾选自动选择'
    if (pool.value && !pools.value.some(item => item.value === pool.value)) return '已选分组当前不可用，请重新选择'
    return ''
  }
  return !automatic.value && props.allowAuto && !channel.value ? '请选择渠道，或明确勾选自动选择' : ''
})
watch(
  [automatic, selected, protocol, pool, selectionError, () => props.loading],
  () =>
    emit(
      'valid',
      props.allowScope
        ? !props.loading && !selectionError.value
        : automatic.value ||
            (!!selected.value && selected.value.kind === protocol.value && poolId(selected.value) === pool.value)
    ),
  { immediate: true }
)
function selectProtocol(value: string | null) {
  if (protocol.value === value) return
  protocol.value = value ?? ''
  pool.value = !props.allowScope && pools.value.length === 1 ? pools.value[0]!.value : ''
  channel.value = ''
  model.value = ''
  emit('selection', '', '')
}
function selectPool(value: string | null) {
  pool.value = value ?? ''
  channel.value = ''
  model.value = ''
  emit('selection', '', '')
}
function selectChannel(value: string | null) {
  const id = value ?? ''
  const option = channels.value.find(option => option.id === id)
  const selectedModel = option?.defaultModel ?? ''
  channel.value = id
  if (props.allowScope && option) {
    protocol.value = option.kind
    pool.value = poolId(option)
  }
  if (!id && props.allowAuto && !props.allowScope) automatic.value = true
  model.value = selectedModel
  emit('selection', id, selectedModel)
  emit('select', id)
}
function selectModel(value: string | null) {
  const option = modelOptions.value.find(item => item.value === value)
  if (props.allowScope && option) {
    automatic.value = false
    protocol.value = option.channel.kind
    pool.value = poolId(option.channel)
    channel.value = option.channel.id
    emit('select', channel.value)
  }
  model.value = option?.model ?? value ?? ''
  emit('selection', channel.value, model.value)
}
function selectAutomatic(value: boolean | null) {
  automatic.value = !!value
  if (automatic.value) {
    channel.value = ''
    if (props.allowScope) {
      protocol.value = ''
      pool.value = ''
    }
    emit('select', '')
  }
}
watch(
  [() => props.options, channel],
  () => {
    if (props.allowScope) return
    if (selected.value) {
      automatic.value = false
      protocol.value = selected.value.kind
      pool.value = poolId(selected.value)
    } else if (!props.allowScope && !protocol.value && protocols.value.length === 1) {
      protocol.value = protocols.value[0]!.value
      if (pools.value.length === 1) pool.value = pools.value[0]!.value
    }
  },
  { immediate: true }
)
</script>
