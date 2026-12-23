<template>
  <section :aria-labelledby="`builtin-${id}-heading`">
    <div class="section-heading pt-3 flex flex-wrap items-center justify-between gap-2">
      <h3 :id="`builtin-${id}-heading`" tabindex="-1" class="scroll-mt-20 text-base font-bold">
        {{ title }}<span v-if="dirty" class="ml-2 text-xs text-warning">未保存</span>
      </h3>
      <UiButton
        v-if="draft && (dirty || notice?.type === 'warning' || notice?.type === 'error')"
        variant="outlined"
        size="small"
        :disabled="saving || loading || checking"
        @click="reload"
      >
        重新读取
      </UiButton>
    </div>
    <ConfirmDialog v-bind="confirmDialog" />
    <UiAlert v-if="notice" class="mb-4" :type="notice.type">{{ title }} · {{ notice.message }}</UiAlert>
    <p v-if="loading" role="status">正在读取技能设置…</p>
    <UiForm v-else-if="draft" :disabled="checking || saving" @submit.prevent="save">
      <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
        <UiSwitch label="使用本机配置" :model-value="draft.local" @update:model-value="changeConnection($event)" />
        <UiButton variant="outlined" size="small" :loading="checking" prepend-icon="mdi-refresh" @click="check"
          >检查连接</UiButton
        >
      </div>
      <div class="grid gap-4 md:grid-cols-2">
        <UiInput
          label="网关地址"
          :model-value="draft.url"
          :readonly="draft.local"
          placeholder="https://gateway.example.org"
          @update:model-value="changeConnection(false, $event)"
        />
        <UiInput
          v-model="draft.key"
          label="代理访问密钥"
          :readonly="draft.local"
          type="password"
          autocomplete="new-password"
          :password-toggle="!draft.local"
          :placeholder="draft.hasKey ? (draft.local ? '使用本机代理 Key' : '已保存，留空不更换') : '未配置代理 Key'"
        />
      </div>
      <div v-if="image" class="mt-5 grid gap-4 md:grid-cols-2">
        <div class="min-w-0">
          <UiSelect
            :model-value="draft.model"
            label="默认图片模型"
            :items="models"
            :loading="suggestionsLoading"
            searchable
            editable
            placeholder="请选择或输入模型"
            @update:model-value="draft.model = $event ?? ''"
          />
          <p v-if="suggestionsError" class="mt-1 text-xs text-warning" role="status">
            读取模型建议失败：{{ suggestionsError }}
          </p>
        </div>
        <UiInput v-model="draft.download_proxy" label="图片下载代理" placeholder="留空直接下载" />
        <UiSelect
          :model-value="draft.size"
          label="图片尺寸"
          :items="['auto', '1K', '2K', '4K', '1024x1024', '1536x1024', '1024x1536']"
          searchable
          editable
          clearable
          placeholder="默认尺寸或输入宽x高"
          @update:model-value="draft.size = $event ?? ''"
        />
        <UiSelect v-model="draft.quality" label="图片质量" :items="qualities" item-value="value" item-title="title" />
        <UiSelect v-model="draft.format" label="输出格式" :items="formats" item-value="value" item-title="title" />
        <UiInput v-model.number="draft.count" type="number" min="1" max="10" label="图片数量（1–10）" />
      </div>
      <ResearchPreferences v-else v-model="draft" :sources="sources" :default-save-dir="local?.researchDir" />
      <SettingsSaveAction type="submit" :disabled="!dirty || checking" :loading="saving"
        >保存{{ title }}设置</SettingsSaveAction
      >
    </UiForm>
    <UiButton v-else variant="outlined" @click="load()">重新加载</UiButton>
  </section>
</template>

<script setup lang="ts">
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import UiForm from '@/shared/ui/form/Form.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import ResearchPreferences from '@/features/settings/components/ResearchPreferences.vue'
import type { useBuiltinSkillSettings } from '@/features/settings/composables/useBuiltinSkillSettings'

const props = defineProps<{ editor: ReturnType<typeof useBuiltinSkillSettings>; title: string; saving: boolean }>()
const { id, loading, draft, local, sources, notice, checking, check, load, changeConnection, save, dirty } =
  props.editor
const { models, suggestionsLoading, suggestionsError } = props.editor
const image = id === 'generate-image'
const { askConfirm, dialog: confirmDialog } = useConfirm()
function reload() {
  askConfirm({
    title: `重新读取${props.title}设置？`,
    message: '将放弃此项未保存的修改，其他技能草稿会保留。',
    confirmText: '重新读取',
    action: async () => {
      await load(true)
    }
  })
}
const qualities = [
  { title: '自动', value: '' },
  { title: '低', value: 'low' },
  { title: '中', value: 'medium' },
  { title: '高', value: 'high' }
]
const formats = [
  { title: '跟随渠道', value: '' },
  ...['png', 'jpeg', 'webp', 'gif', 'svg'].map(value => ({ title: value.toUpperCase(), value }))
]
</script>
