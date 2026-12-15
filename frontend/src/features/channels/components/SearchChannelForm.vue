<template>
  <UiForm class="mt-5" :disabled="saving" @submit.prevent="submit">
    <fieldset :disabled="readonly" :inert="readonly" class="grid min-w-0 gap-4 md:grid-cols-2">
      <UiInput v-model="draft.name" required label="渠道名称" autocomplete="off" />
      <UiSelect
        :model-value="draft.provider"
        :items="providerItems"
        item-title="title"
        item-value="value"
        label="服务商"
        @update:model-value="changeProvider"
      />
      <UiInput
        :model-value="draft.url"
        required
        label="服务地址"
        hint="更换服务地址后需重新填写密钥。"
        persistent-hint
        type="url"
        autocomplete="off"
        @update:model-value="changeUrl"
      />
      <UiSelect
        v-model="draft.capabilities"
        :items="capabilities"
        multiple
        item-title="title"
        item-value="value"
        inline-chips
        label="支持能力"
      />
      <UiSelect
        :model-value="draft.auth"
        label="鉴权方式"
        :items="authMethods"
        item-title="title"
        item-value="value"
        @update:model-value="changeAuth"
      />
      <UiInput
        v-if="draft.auth === 'header' || draft.auth === 'query'"
        v-model="draft.authName"
        :label="draft.auth === 'header' ? '请求头名称' : '查询参数名称'"
        required
      />
      <UiInput
        v-if="draft.auth !== 'none'"
        v-model="draft.key"
        class="md:col-span-2"
        type="password"
        password-toggle
        autocomplete="new-password"
        label="服务商 API Key"
        :required="draft.enabled"
      />
      <UiSelect
        :model-value="draft.proxyMode || 'inherit'"
        label="出站代理"
        :items="proxyModeOptions"
        item-title="title"
        item-value="value"
        @update:model-value="changeProxyMode"
      />
      <UiInput
        v-if="draft.proxyMode === 'custom'"
        v-model.trim="draft.proxyUrl"
        label="代理地址"
        type="password"
        password-toggle
        autocomplete="new-password"
        required
      />
      <UiInput v-model.number="draft.priority" type="number" label="优先级（数值越大越优先）" />
      <UiInput v-model.number="draft.maxConcurrent" type="number" min="0" max="256" label="并发上限（0–256）" />
      <UiInput v-model="tagText" label="专业方向" placeholder="通用，代码，学术" hint="多个方向用逗号分隔" />
      <UiSwitch v-model="draft.enabled" class="self-end" label="启用渠道" />
      <SearchTemplateEditor v-if="draft.provider === 'custom'" v-model="draft" class="md:col-span-2" />
      <UiTextarea
        v-model="draft.instructions"
        :rows="5"
        label="公开使用说明"
        placeholder="适合搜什么（如中文时政、学术论文、代码文档）&#10;检索有什么讲究（支持语法、时间/域名过滤、返回条数）&#10;特殊字段含义（如 snippet 是摘要还是全文片段）"
        hint="随渠道能力公开，请勿填写密钥"
      />
      <UiTextarea
        v-model="draft.note"
        :rows="5"
        label="私有备注（仅管理台可见）"
        placeholder="只保存在本机配置，不会返回给 Agent 或 API 调用方。可记录密钥归属、额度、到期时间等。"
      />
    </fieldset>
    <UiAlert v-if="message" type="error" class="mt-4">{{ message }}</UiAlert>
    <div class="sticky bottom-0 mt-5 flex flex-wrap justify-end gap-2 border-t border-border bg-surface py-3">
      <UiButton variant="outlined" @click="emit('cancel')">取消</UiButton>
      <UiButton :disabled="readonly" color="primary" type="submit" prepend-icon="mdi-content-save" :loading="saving"
        >保存渠道</UiButton
      >
    </div>
    <ConfirmDialog v-bind="dialog" />
  </UiForm>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { validateProxyUrl } from '@/shared/utils/proxyUrl'
import { proxyModeOptions } from '@/features/channels/composables/useChannelModalOptions'
import SearchTemplateEditor from '@/features/channels/components/SearchTemplateEditor.vue'
import { operationTitles, providerFields, searchProviders } from '@/features/channels/utils/searchProviders'
import type { SearchChannel, SearchProvider } from '@/types/search'

const props = defineProps<{ saving: boolean; readonly?: boolean }>()
const emit = defineEmits<{ submit: []; cancel: [] }>()
const draft = defineModel<SearchChannel>({ required: true })
const message = ref('')
const tagText = ref(draft.value.tags.join('，'))
watch(tagText, text => {
  draft.value.tags = [
    ...new Set(
      text
        .split(/[，,]/)
        .map(t => t.trim())
        .filter(Boolean)
    )
  ]
})
const { askConfirm, dialog } = useConfirm()
const providerItems = Object.entries(searchProviders).map(([value, preset]) => ({ title: preset.title, value }))
const capabilities = computed(() =>
  searchProviders[draft.value.provider].capabilities.map(value => ({ title: operationTitles[value], value }))
)
const authMethods = [
  { title: 'Bearer Token', value: 'bearer' },
  { title: '请求头', value: 'header' },
  { title: '查询参数', value: 'query' },
  { title: '无鉴权', value: 'none' }
]

function changeProvider(provider: SearchProvider) {
  if (provider === draft.value.provider) return
  const action = () => {
    draft.value = { ...draft.value, ...providerFields(provider) }
  }
  if (!draft.value.key && !draft.value.template) return action()
  askConfirm({ confirmText: '切换服务商', message: '切换服务商会重置地址、鉴权、密钥、能力和模板。确认切换？', action })
}

function changeUrl(url: string) {
  if (url.trim() !== draft.value.url.trim()) draft.value.key = ''
  draft.value.url = url
}

function changeAuth(auth: SearchChannel['auth']) {
  if (auth === draft.value.auth) return
  draft.value.auth = auth
  draft.value.authName = ''
  if (auth === 'none') draft.value.key = ''
}

function changeProxyMode(mode: SearchChannel['proxyMode']) {
  draft.value.proxyMode = mode
  if (mode !== 'custom') delete draft.value.proxyUrl
}

function submit() {
  if (props.saving || props.readonly) return
  const channel = draft.value
  const proxyValid = channel.proxyMode !== 'custom' || validateProxyUrl(channel.proxyUrl ?? '')
  if (!channel.name.trim() || !channel.url.trim()) message.value = '请填写渠道名称和服务地址'
  else if (!channel.capabilities.length) message.value = '请至少选择一项能力'
  else if (channel.enabled && channel.auth !== 'none' && !channel.key.trim())
    message.value = '请填写该服务地址的 API Key'
  else if (proxyValid !== true) message.value = proxyValid
  else if (!Number.isInteger(channel.priority) || !Number.isInteger(channel.maxConcurrent))
    message.value = '优先级和并发上限须为整数'
  else {
    message.value = ''
    emit('submit')
  }
}
</script>
