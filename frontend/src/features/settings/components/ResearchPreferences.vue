<template>
  <div class="mt-5 grid gap-4 md:grid-cols-2">
    <h4 class="text-sm font-semibold md:col-span-2">研究偏好与资料来源</h4>
    <UiSelect v-model="draft.mode" label="研究模式" :items="modes" item-title="title" item-value="value" />
    <UiInput v-model="draft.language" label="搜索语言" placeholder="按问题选择" />
    <UiSelect
      class="md:col-span-2"
      label="允许使用的渠道"
      :model-value="draft.channels"
      :items="available"
      item-title="title"
      item-value="value"
      multiple
      closable-chips
      clearable
      :disabled="!sources"
      :placeholder="sources ? '全部可用渠道' : '检查连接后选择'"
      @update:model-value="selectChannels"
    />
    <UiSelect
      v-model="draft.searchId"
      label="首选搜索渠道"
      :items="choices('search')"
      item-title="title"
      item-value="value"
      :disabled="!sources"
    />
    <UiSelect
      v-model="draft.readId"
      label="首选读取渠道"
      :items="choices('read')"
      item-title="title"
      item-value="value"
      :disabled="!sources"
    />
    <UiInput v-model.number="draft.limit" label="单次结果数" type="number" min="1" />
    <UiInput v-model.number="draft.seconds" label="时间预算（秒）" type="number" min="1" />
    <UiInput v-model.number="draft.searches" label="最多搜索次数" type="number" min="1" />
    <UiInput v-model.number="draft.reads" label="最多读取次数" type="number" min="1" />
    <div class="md:col-span-2 grid gap-3 md:grid-cols-[auto_minmax(0,1fr)] md:items-end">
      <UiSwitch v-model="draft.saveSources" label="保存研究资料" />
      <UiInput
        v-model="draft.saveDir"
        label="资料保存目录（Markdown）"
        :placeholder="defaultSaveDir || '填写绝对路径'"
        :hint="
          draft.saveSources ? '按研究编号创建子目录并保存为 .md 文件，留空时本机模式使用程序目录下的 Research' : ''
        "
        persistent-hint
      />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import type { AvailableSource, BuiltinSkillSettings } from '@/types/builtinSkillSettings'
import type { SearchOperation } from '@/types/search'
const draft = defineModel<BuiltinSkillSettings>({ required: true })
const props = defineProps<{ sources?: AvailableSource[]; defaultSaveDir?: string }>()
const modes = [
  { title: '快速查询', value: 'quick' },
  { title: '标准', value: 'standard' },
  { title: '深入研究', value: 'deep' },
  { title: '领域探索', value: 'explore' }
]
function item(channel: AvailableSource) {
  return { title: channel.name + ' · ' + channel.id, value: channel.id }
}
const available = computed(() => (props.sources ?? []).map(item))

function choices(operation: SearchOperation) {
  const allowed = draft.value.channels
  const items = (props.sources ?? []).filter(
    channel => (!allowed.length || allowed.includes(channel.id)) && channel.capabilities.includes(operation)
  )
  return [{ title: '自动选择', value: '' }, ...items.map(item)]
}

function selectChannels(ids: string[]) {
  draft.value.channels = ids
  if (!ids.length) return
  if (!ids.includes(draft.value.searchId)) draft.value.searchId = ''
  if (!ids.includes(draft.value.readId)) draft.value.readId = ''
}
</script>
