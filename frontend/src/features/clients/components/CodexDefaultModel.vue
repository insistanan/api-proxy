<template>
  <section class="agent-config-callout mb-4">
    <div class="agent-config-callout__title">
      <UiIcon size="18">mdi-lightning-bolt</UiIcon>
      默认模型
    </div>
    <div class="grid grid-cols-12 gap-4">
      <UiSelect
        v-model="draft.model"
        searchable
        class="min-w-0 col-span-12 sm:col-span-5"
        :items="modelOptions"
        item-title="title"
        item-value="value"
        label="model"
        :disabled="busy || !models.length"
      />
      <UiSelect
        v-model="draft.effort"
        class="min-w-0 col-span-12 sm:col-span-4"
        :items="effortOptions"
        label="推理强度"
        :hint="draft.persistentMode ? 'Persistent 模式已接管推理强度' : undefined"
        :disabled="busy || !draft.model || draft.persistentMode"
      />
      <div class="min-w-0 col-span-12 sm:col-span-3 flex items-end">
        <UiButton
          color="primary"
          prepend-icon="mdi-content-save"
          :loading="saving"
          :disabled="!draft.model || !dirty || (busy && !saving)"
          block
          @click="emit('save', { ...draft })"
        >
          {{ dirty ? '写入 config.toml' : '已是当前默认' }}
        </UiButton>
      </div>
      <div class="min-w-0 col-span-12 flex flex-wrap items-center gap-x-6 gap-y-2 border-t border-border/60 pt-3">
        <UiSwitch v-model="draft.fastMode" label="Fast 模式" :hint="fastHint" :disabled="busy || !draft.model" />
        <UiSwitch
          v-model="draft.persistentMode"
          label="Persistent 模式"
          :hint="persistentHint"
          :disabled="busy || !draft.model"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import type { CodexCatalogModel } from '@/types'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { PERSISTENT_EFFORT, type CodexDefaultSelection } from '@/features/clients/utils/codexCatalog'

const props = defineProps<{
  saved: CodexDefaultSelection
  models: CodexCatalogModel[]
  busy?: boolean
  saving: boolean
}>()
const emit = defineEmits<{ save: [selection: CodexDefaultSelection] }>()
const draft = reactive({ ...props.saved })
const modelOptions = computed(() =>
  props.models.map(model => ({
    title: model.displayName ? `${model.slug}（${model.displayName}）` : model.slug,
    value: model.slug
  }))
)
const selected = computed(() => props.models.find(item => item.slug === draft.model))
const effortOptions = computed(() => [
  { title: '跟随模型默认', value: '' },
  ...(selected.value?.reasoningLevels ?? [])
    .filter(level => level !== PERSISTENT_EFFORT)
    .map(level => ({ title: level, value: level }))
])
const fastHint = computed(() => {
  if (!draft.model) return ''
  if (draft.fastMode && !selected.value?.supportsFast) return '保存时同步为该模型启用 Fast'
  return 'service_tier = fast'
})
const persistentHint = computed(() => {
  if (!draft.model) return ''
  if (draft.persistentMode && !selected.value?.supportsPersistent) return '保存时同步为该模型启用 Persistent'
  return 'model_reasoning_effort = persistent'
})

function changedFrom(saved: CodexDefaultSelection) {
  return (
    draft.model !== saved.model ||
    draft.fastMode !== saved.fastMode ||
    draft.persistentMode !== saved.persistentMode ||
    (!draft.persistentMode && draft.effort !== saved.effort)
  )
}
const dirty = computed(() => changedFrom(props.saved))

watch(
  () => draft.model,
  () => {
    const model = selected.value
    if (!model) return
    if (draft.effort && !model.reasoningLevels.includes(draft.effort)) draft.effort = ''
    if (!model.supportsFast) draft.fastMode = false
    if (!model.supportsPersistent) draft.persistentMode = false
  },
  { immediate: true }
)

// 目录操作会刷新整个配置。用刷新前的基线判断是否应保留用户尚未写入的选择。
watch(
  () => props.saved,
  (saved, previous) => {
    if (!changedFrom(previous)) Object.assign(draft, saved)
  }
)

defineExpose({ dirty })
</script>
