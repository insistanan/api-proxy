<template>
  <div class="space-y-3 border-y border-border py-4">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h3 class="font-semibold">自定义接口</h3>
      <div class="flex flex-wrap gap-2">
        <UiButton size="small" variant="outlined" @click="example(false)">通用模板</UiButton>
        <UiButton size="small" variant="outlined" @click="example(true)">DuckDuckGo（SerpApi）示例</UiButton>
      </div>
    </div>
    <JsonPreviewTrigger v-if="draft.template" :data="draft.template" title="搜索渠道模板" label="查看完整模板" />
    <UiTextarea
      v-model="draft.template"
      class="font-mono"
      :rows="12"
      spellcheck="false"
      label="请求与响应模板（JSON）"
    />
    <div class="flex flex-wrap items-center gap-2">
      <UiSelect
        v-model="operation"
        class="w-40"
        label="预览能力"
        :items="operationItems"
        item-title="title"
        item-value="value"
      />
    </div>
    <UiTextarea v-model="sample" label="样例响应（JSON）" :rows="4" spellcheck="false" class="font-mono" />
    <div class="flex flex-wrap items-center gap-2">
      <UiButton
        size="small"
        variant="tonal"
        prepend-icon="mdi-code-json"
        :disabled="!sample.trim() || !draft.template.trim()"
        :loading="previewing"
        @click="preview"
        >转换预览</UiButton
      >
      <JsonPreviewTrigger v-if="result !== undefined" title="转换结果" :data="result" label="查看转换结果" />
    </div>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <ConfirmDialog v-bind="dialog" />
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { searchApi } from '@/api/search'
import type { SearchChannel, SearchOperation } from '@/types/search'
import { apiErrorText } from '@/shared/services/http'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { standardTemplate, duckDuckGoTemplate } from '@/features/channels/utils/searchProviders'

const draft = defineModel<SearchChannel>({ required: true })
const { askConfirm, dialog } = useConfirm()
const operationItems = [
  { title: '搜索', value: 'search' },
  { title: '读取正文', value: 'read' }
]
const operation = ref<SearchOperation>('search')
const sample = ref('')
const previewing = ref(false)
const result = ref<unknown>()
const error = ref('')
let version = 0

watch([sample, operation, () => draft.value.template], () => {
  version++
  result.value = undefined
  error.value = ''
})

function example(duck: boolean) {
  askConfirm({
    message: duck
      ? '替换模板、样例和渠道连接为 SerpApi，并清空现有密钥？'
      : '替换模板和样例，并同时启用搜索与读取正文？',
    confirmText: '使用示例',
    action: () => {
      operation.value = 'search'
      if (duck) {
        draft.value = {
          ...draft.value,
          url: 'https://serpapi.com',
          auth: 'query',
          authName: 'api_key',
          key: '',
          capabilities: ['search'],
          template: duckDuckGoTemplate
        }
        sample.value = JSON.stringify({
          organic_results: [{ title: '示例标题', link: 'https://example.org/doc', snippet: '示例摘要' }]
        })
      } else {
        draft.value = { ...draft.value, template: standardTemplate, capabilities: ['search', 'read'] }
        sample.value = JSON.stringify({
          data: { hits: [{ name: '示例标题', link: 'https://example.org/doc', summary: '示例摘要' }] }
        })
      }
    }
  })
}

async function preview() {
  if (previewing.value) return
  const current = version
  error.value = ''
  result.value = undefined
  previewing.value = true
  try {
    const value = await searchApi.preview(draft.value.template, operation.value, JSON.parse(sample.value))
    if (current === version) result.value = value
  } catch (cause) {
    if (current === version)
      error.value = cause instanceof SyntaxError ? '样例响应不是有效的 JSON' : apiErrorText(cause)
  } finally {
    previewing.value = false
  }
}
</script>
