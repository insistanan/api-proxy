<template>
  <UiCard>
    <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
      <div class="flex items-center gap-2">
        <UiIcon color="primary">mdi-swap-horizontal</UiIcon>
        <span class="text-base font-bold">模型重定向 (可选)</span>
      </div>
    </div>

    <div class="p-4 pt-2">
      <!-- 现有映射列表：按 orderValue 从上到下匹配，先命中先生效 -->
      <div v-if="Object.keys(modelValue).length" class="mb-4">
        <div class="text-xs text-muted-foreground mb-2">
          按从上到下的顺序匹配，先命中先生效；拖拽调整优先级，新增规则排在最后。
        </div>
        <draggable
          :list="orderedSources"
          item-key="source"
          handle=".mapping-source-drag-handle"
          class="space-y-2"
          :animation="150"
          ghost-class="mapping-target-ghost"
          @change="emitOrder"
        >
          <template #item="{ element: source }">
            <UiListItem class="mb-0" rounded="lg" color="surface-variant">
              <template #prepend>
                <UiIcon size="small" class="mapping-source-drag-handle" title="拖拽调整匹配优先级"
                  >mdi-drag-vertical</UiIcon
                >
                <UiIcon size="small" color="primary">mdi-arrow-right</UiIcon>
              </template>
              <span class="block">
                <div class="flex flex-col gap-1">
                  <div class="flex items-center gap-2">
                    <code class="text-xs font-bold">{{ source }}</code>
                    <UiIcon size="small" color="primary">mdi-arrow-right</UiIcon>
                    <UiBadge size="x-small" color="info" variant="tonal"
                      >{{ modelValue[source]?.length ?? 0 }} 个备选</UiBadge
                    >
                  </div>
                  <draggable
                    :list="modelValue[source]"
                    :item-key="getTargetKey"
                    handle=".mapping-target-drag-handle"
                    class="flex flex-wrap gap-1 mt-1"
                    :animation="150"
                    ghost-class="mapping-target-ghost"
                    @change="reorderTargets(source, modelValue[source])"
                  >
                    <template #item="{ element: target }">
                      <UiBadge size="x-small" :color="isChannelUnavailable(source, target) ? 'warning' : undefined">
                        <UiIcon size="12" class="mapping-target-drag-handle mr-1" title="拖拽调整优先级">
                          mdi-drag-vertical
                        </UiIcon>
                        <code class="text-xs">{{ target }}</code>
                        <span v-if="allowTargetChannel && getTargetChannelId(source, target)" class="text-xs ml-1">
                          @ {{ getTargetChannelLabel(source, target) }}
                        </span>
                        <button
                          type="button"
                          class="mapping-target-remove ml-1 inline-flex items-center"
                          title="删除该目标"
                          @mousedown.stop
                          @touchstart.stop
                          @click.stop="removeTarget(source, target)"
                        >
                          <UiIcon size="12">mdi-close</UiIcon>
                        </button>
                      </UiBadge>
                    </template>
                  </draggable>
                </div>
              </span>
              <template #append>
                <UiButton
                  size="small"
                  color="error"
                  icon
                  variant="text"
                  title="删除所有映射"
                  @click="removeSource(source)"
                >
                  <UiIcon size="small" color="error">mdi-delete</UiIcon>
                </UiButton>
              </template>
            </UiListItem>
          </template>
        </draggable>
      </div>

      <!-- 添加新映射 -->
      <div class="flex items-center gap-2 mb-3">
        <UiButton size="small" color="primary" variant="tonal" @click="localSource = '*'">
          使用 * 匹配任意源模型
        </UiButton>
      </div>
      <div class="flex items-center gap-2">
        <UiSelect
          :key="imageMode ? 'source-list' : 'source-input'"
          v-model="localSource"
          :searchable="!imageMode"
          :creatable="!imageMode"
          :label="imageMode ? '客户端图片模型' : '源模型名'"
          :placeholder="imageMode ? undefined : '选择或输入源模型名'"
          :items="sourceOptions"
          class="flex-1-1"
          clearable
          @keyup.enter="!imageMode && addMapping()"
        />
        <UiIcon color="primary">mdi-arrow-right</UiIcon>
        <UiSelect
          v-if="allowTargetChannel"
          v-model="localChannelId"
          label="目标渠道（可选）"
          :items="targetChannelOptions"
          item-title="title"
          item-value="value"
          class="flex-1-1"
          placeholder="沿用本渠道"
          clearable
          no-data-text="没有可用的同协议渠道"
        />
        <UiIcon v-if="allowTargetChannel" color="primary">mdi-arrow-right</UiIcon>
        <UiSelect
          :key="imageMode ? 'image-input' : 'model-input'"
          v-model="localTarget"
          searchable
          creatable
          :label="imageMode ? '图片生成工具模型' : '目标模型名'"
          :placeholder="imageMode ? '选择或输入图片生成工具模型' : '选择或输入上游模型名'"
          :items="availableTargetOptions"
          :loading="activeTargetModels?.loading ?? false"
          :no-data-text="targetEmptyText"
          class="flex-1-1"
          clearable
          @update:menu="onTargetMenuChange"
          @keyup.enter="addMapping"
        />
        <UiButton color="secondary" variant="elevated" :disabled="!isValid" @click="addMapping"> 添加 </UiButton>
      </div>
      <div v-if="activeTargetModels?.error" class="text-destructive text-xs mt-2">
        {{ activeTargetModels.error }}
      </div>
      <div v-else-if="localSource && existingTargets.length" class="text-xs text-muted-foreground mt-2">
        当前源模型已配置 {{ existingTargets.length }} 个目标，可继续追加。
      </div>
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { ref, computed, watch } from 'vue'
import draggable from 'vuedraggable'
import { modelOptionValue, syncModelMappingOrder } from '@/features/channels/composables/useChannelEditor'
import type { TargetModelCandidates } from '@/features/channels/composables/useChannelModels'

type Option = { title: string; value: string }

const props = defineProps<{
  /** 源模型 -> 目标模型列表 */
  modelValue: Record<string, string[]>
  /** 源键匹配顺序：越靠前优先级越高 */
  orderValue: string[]
  /** 源模型 -> 目标模型 -> 目标渠道 ID（未登记即沿用本渠道） */
  channelValue: Record<string, Record<string, string>>
  modelSuggestions: Option[]
  /** 目标模型候选、加载状态和错误按渠道归在一起；空键表示本渠道。 */
  targetModelsByChannel: Partial<Record<string, TargetModelCandidates>>
  /** 目标渠道候选（同协议、可用） */
  targetChannelOptions: Option[]
  imageMode?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [value: Record<string, string[]>]
  'update:orderValue': [value: string[]]
  'update:channelValue': [value: Record<string, Record<string, string>>]
  /** 目标模型下拉获得焦点；channelId 为空串表示本渠道 */
  'fetch-models': [channelId: string]
}>()

const localSource = ref('')
const localTarget = ref('')
const localChannelId = ref<string | null>(null)

const allowTargetChannel = computed(() => !props.imageMode)
const selectedChannelId = computed(() => (props.imageMode ? '' : (localChannelId.value ?? '')))
const selectedSource = computed(() => modelOptionValue(localSource.value))
const selectedTarget = computed(() => modelOptionValue(localTarget.value))

const channelNameById = computed(() => new Map(props.targetChannelOptions.map(option => [option.value, option.title])))

const activeTargetModels = computed(() => props.targetModelsByChannel[selectedChannelId.value])
const sourceOptions = computed(() => [{ title: '*（任意源模型）', value: '*' }, ...props.modelSuggestions])

const targetEmptyText = computed(() => {
  if (props.imageMode) return undefined
  return activeTargetModels.value?.loading ? '正在获取模型…' : '暂无模型，可输入模型名'
})
const existingTargets = computed(() => (selectedSource.value && props.modelValue[selectedSource.value]) || [])

const availableTargetOptions = computed(() => {
  const existing = new Set(existingTargets.value)
  const candidates = props.imageMode ? props.modelSuggestions : (activeTargetModels.value?.options ?? [])
  return candidates.filter(opt => !existing.has(opt.value))
})

const isValid = computed(
  () => !!selectedSource.value && !!selectedTarget.value && !existingTargets.value.includes(selectedTarget.value)
)

// 切换目标渠道后，已选目标模型属于旧渠道的候选，必须清空
watch(selectedChannelId, () => {
  localTarget.value = ''
})

const getTargetKey = (target: string): string => target

/** 按当前映射键同步后的源键顺序（orderValue 中失效的键会被剪掉，新键追加到末尾）。 */
const orderedSources = computed(() => syncModelMappingOrder(props.orderValue, props.modelValue))

const emitOrder = () => {
  emit('update:orderValue', [...orderedSources.value])
}

const getTargetChannelId = (source: string, target: string): string => props.channelValue[source]?.[target] ?? ''

// 目标渠道不在候选列表中（已禁用、熔断 Open、被删除或不同协议）时视为不可用
const isChannelUnavailable = (source: string, target: string): boolean => {
  const channelId = getTargetChannelId(source, target)
  return !!channelId && !channelNameById.value.has(channelId)
}

const getTargetChannelLabel = (source: string, target: string): string => {
  const channelId = getTargetChannelId(source, target)
  if (!channelId) return ''
  return channelNameById.value.get(channelId) ?? '不可用渠道'
}

const onTargetMenuChange = (open: boolean) => {
  if (open && !props.imageMode) emit('fetch-models', selectedChannelId.value)
}

/** 返回登记了目标渠道的副本：channelId 为空时移除该目标的登记，并剪掉空的源条目。 */
const withTargetChannel = (
  channels: Record<string, Record<string, string>>,
  source: string,
  target: string,
  channelId: string
): Record<string, Record<string, string>> => {
  const updated = { ...channels }
  const sourceChannels = { ...(updated[source] || {}) }
  if (channelId) {
    sourceChannels[target] = channelId
  } else {
    delete sourceChannels[target]
  }
  if (Object.keys(sourceChannels).length > 0) {
    updated[source] = sourceChannels
  } else {
    delete updated[source]
  }
  return updated
}

const addMapping = () => {
  if (!isValid.value) return
  const src = selectedSource.value
  const tgt = selectedTarget.value
  emit('update:modelValue', { ...props.modelValue, [src]: [...existingTargets.value, tgt] })
  // 新源规则排在最后；已有源规则追加目标时保持原优先级。
  const order = orderedSources.value.filter(source => source !== src)
  if (!props.modelValue[src]) {
    order.push(src)
  }
  emit('update:orderValue', order)
  if (selectedChannelId.value) {
    emit('update:channelValue', withTargetChannel(props.channelValue, src, tgt, selectedChannelId.value))
  }
  localTarget.value = ''
}

const removeTarget = (source: string, target: string) => {
  const updated = { ...props.modelValue }
  if (!updated[source]) return
  updated[source] = updated[source].filter(t => t !== target)
  if (updated[source].length === 0) {
    delete updated[source]
    emit(
      'update:orderValue',
      orderedSources.value.filter(s => s !== source)
    )
  }
  emit('update:modelValue', updated)
  emit('update:channelValue', withTargetChannel(props.channelValue, source, target, ''))
}

const reorderTargets = (source: string, targets: string[]) => {
  const updated = { ...props.modelValue, [source]: [...targets] }
  emit('update:modelValue', updated)
}

const removeSource = (source: string) => {
  const updated = { ...props.modelValue }
  delete updated[source]
  emit('update:modelValue', updated)
  emit(
    'update:orderValue',
    orderedSources.value.filter(s => s !== source)
  )
  const updatedChannels = { ...props.channelValue }
  delete updatedChannels[source]
  emit('update:channelValue', updatedChannels)
}
</script>

<style scoped>
@reference "@/styles/index.css";

.mapping-source-drag-handle,
.mapping-target-drag-handle {
  @apply cursor-grab;
}

.mapping-source-drag-handle:active,
.mapping-target-drag-handle:active {
  @apply cursor-grabbing;
}

.mapping-target-ghost {
  @apply opacity-45;
}
</style>
