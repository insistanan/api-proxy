<template>
  <AppDialog
    v-model="form.visible"
    :title="form.editing ? `编辑模型：${form.slug}` : '新增模型'"
    size="lg"
    :confirm="{
      text: form.editing ? '保存修改' : '新增模型',
      icon: 'mdi-content-save',
      loading: saving,
      disabled: !formValid
    }"
    :cancel-action="requestCloseForm"
    @confirm="saveModel"
  >
    <UiAlert v-if="editingBuiltin && !editingBuiltin.builtinModified" type="info" class="mb-4">
      这是 Codex 内置模型。保存修改后将保留你的设置，不再随 Codex 官方更新；之后可在列表中恢复官方版本。
    </UiAlert>
    <div class="grid grid-cols-12 gap-4">
      <div class="min-w-0 col-span-12 sm:col-span-6">
        <UiInput
          v-if="!form.editing"
          v-model.trim="form.slug"
          label="Slug"
          density="comfortable"
          placeholder="例如 my-deepseek"
          :error-messages="slugError"
        />
        <UiInput v-else v-model="form.slug" label="Slug" density="comfortable" disabled />
      </div>
      <UiInput
        v-model.trim="form.displayName"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="显示名称"
        density="comfortable"
        placeholder="留空则使用 slug"
      />
      <UiInput v-model.trim="form.description" class="min-w-0 col-span-12" label="描述" density="comfortable" />
      <div class="min-w-0 col-span-12 sm:col-span-6">
        <UiInput
          v-model.number="form.contextWindow"
          type="number"
          label="上下文窗口（tokens）"
          density="comfortable"
          min="1"
        />
        <div class="mt-2 flex flex-wrap gap-1">
          <UiButton
            v-for="preset in CONTEXT_PRESETS"
            :key="preset"
            size="x-small"
            variant="outlined"
            :active="form.contextWindow === preset"
            @click="form.contextWindow = preset"
          >
            {{ formatContextWindow(preset) }}
          </UiButton>
        </div>
      </div>
      <UiSelect
        v-model="form.defaultReasoningLevel"
        class="min-w-0 col-span-12 sm:col-span-6"
        :items="formReasoningLevels"
        label="默认推理档位"
        :disabled="!formReasoningLevels.length"
      />
      <div class="min-w-0 col-span-12 flex flex-wrap items-center gap-x-6 gap-y-2">
        <UiSwitch v-model="form.supportsImage" label="图片输入" />
        <UiSwitch v-model="form.supportsFast" label="Fast 模式" hint="开放 /fast 与 service_tier = fast" />
        <UiSwitch v-model="form.supportsPersistent" label="Persistent 模式" hint="支持长任务持续运行档位" />
      </div>
    </div>
  </AppDialog>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, reactive, watch } from 'vue'
import type { CodexCatalogModel, CodexSettings, SaveCodexModelCatalog } from '@/types'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { PERSISTENT_EFFORT, formatContextWindow, mergeCodexDisplayModels } from '@/features/clients/utils/codexCatalog'

const { askConfirm, dialog: confirmDialog } = useConfirm()
const props = defineProps<{ settings: CodexSettings | null; saving: boolean }>()
const emit = defineEmits<{ save: [payload: SaveCodexModelCatalog, message: string] }>()
const models = computed(() => mergeCodexDisplayModels(props.settings?.catalogModels, props.settings?.builtinModels))

// 新增模型时后端骨架固定支持的常规推理档位（与后端 codexDefaultReasoningLevels 一致）。
const CREATE_REASONING_LEVELS = ['low', 'high', 'max']
// 新增表单默认值。
const CREATE_DEFAULTS = {
  slug: '',
  displayName: '',
  description: '',
  supportsImage: true,
  supportsFast: false,
  supportsPersistent: false,
  contextWindow: 200000,
  defaultReasoningLevel: 'high'
}
const CONTEXT_PRESETS = [128000, 200000, 272000, 400000, 500000, 1000000]

const form = reactive({
  revision: '',
  visible: false,
  editing: false,
  ...CREATE_DEFAULTS
})

const slugPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/

const editingBuiltin = computed(() =>
  form.editing ? models.value.find(model => model.slug === form.slug && model.builtin) : undefined
)

const formReasoningLevels = computed(() => {
  const base = form.editing
    ? (models.value.find(model => model.slug === form.slug)?.reasoningLevels ?? []).filter(
        level => level !== PERSISTENT_EFFORT
      )
    : CREATE_REASONING_LEVELS
  return form.supportsPersistent ? [...base, PERSISTENT_EFFORT] : base
})

const slugError = computed(() => {
  if (!form.slug) return ''
  if (!slugPattern.test(form.slug)) return '仅支持字母、数字、点、下划线和连字符，且以字母或数字开头'
  if (props.settings?.builtinModels.some(model => model.slug === form.slug))
    return '该 slug 属于 Codex 内置模型，请换一个'
  if (models.value.some(model => model.slug === form.slug)) return '该 slug 已存在，请直接编辑'
  return ''
})

const formValid = computed(() => {
  if (!slugPattern.test(form.slug)) return false
  if (!form.editing && slugError.value) return false
  if (!form.contextWindow || form.contextWindow <= 0) return false
  return form.defaultReasoningLevel !== ''
})

watch(
  () => form.supportsPersistent,
  enabled => {
    if (!enabled && form.defaultReasoningLevel === PERSISTENT_EFFORT) {
      form.defaultReasoningLevel = formReasoningLevels.value.includes('high')
        ? 'high'
        : (formReasoningLevels.value[0] ?? '')
    }
  }
)

const { dirty: formDirty, markSaved: rememberModel } = useDraftSnapshot(() => form)
function openModelForm(model?: CodexCatalogModel) {
  const draft = model ?? CREATE_DEFAULTS
  Object.assign(form, {
    revision: props.settings?.catalogRevision ?? '',
    visible: true,
    editing: model !== undefined,
    slug: draft.slug,
    displayName: draft.displayName,
    description: draft.description,
    supportsImage: draft.supportsImage,
    supportsFast: draft.supportsFast,
    supportsPersistent: draft.supportsPersistent,
    contextWindow: draft.contextWindow,
    defaultReasoningLevel: draft.defaultReasoningLevel
  })
  rememberModel()
}

const closeForm = () => {
  form.visible = false
}

function requestCloseForm() {
  if (!formDirty.value) return closeForm()
  askConfirm({
    title: '放弃模型修改',
    message: `放弃“${form.slug || '新模型'}”未保存的修改？默认模型选择会保留。`,
    confirmText: '放弃修改',
    action: closeForm
  })
}

const saveModel = () =>
  emit(
    'save',
    {
      revision: form.revision,
      action: 'upsert',
      slug: form.slug,
      displayName: form.displayName,
      description: form.description,
      supportsImage: form.supportsImage,
      supportsFast: form.supportsFast,
      supportsPersistent: form.supportsPersistent,
      contextWindow: form.contextWindow,
      defaultReasoningLevel: form.defaultReasoningLevel
    },
    form.editing ? `已保存 ${form.slug}` : `已新增 ${form.slug}`
  )

const dirty = computed(() => form.visible && formDirty.value)
function closeIfEditing(slug: string) {
  if (form.visible && form.editing && form.slug === slug) closeForm()
}
defineExpose({ openModelForm, closeForm, closeIfEditing, dirty })
</script>
