<template>
  <UiCard class="settings-card agent-config-panel">
    <div class="agent-config-panel-header">
      <div>
        <div class="agent-config-panel-title">模型目录</div>
        <p class="agent-config-panel-subtitle">模型目录和默认模型单独写入，不随连接配置保存。</p>
      </div>
      <div class="flex items-center gap-2">
        <UiButton
          v-if="settings?.builtinUpdateCount"
          color="primary"
          variant="tonal"
          prepend-icon="mdi-sync"
          :loading="activeWrite?.type === 'syncBuiltin'"
          :disabled="catalogBusy && activeWrite?.type !== 'syncBuiltin'"
          @click="syncBuiltin"
        >
          同步内置（{{ settings.builtinUpdateCount }}）
        </UiButton>
        <UiButton
          color="primary"
          variant="tonal"
          prepend-icon="mdi-plus"
          :disabled="catalogBusy"
          @click="openModelForm()"
          >新增模型</UiButton
        >
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5">
      <UiAlert v-if="settings?.modelsError" type="warning" class="mb-4">
        models.json 解析失败：{{ settings.modelsError }}
      </UiAlert>
      <UiAlert v-else-if="settings?.builtinError" type="warning" class="mb-4">
        内置模型清单获取失败：{{ settings.builtinError }}
      </UiAlert>
      <UiAlert v-if="settings?.builtinUpdateCount" type="info" class="mb-4">
        当前 Codex 内置清单有
        {{ settings.builtinUpdateCount }}
        项与模型目录不一致。同步后未定制的内置模型更新为官方版本，已定制和自定义的模型保持不变。
      </UiAlert>

      <section class="agent-config-callout mb-4">
        <div class="agent-config-callout__title">
          <UiIcon size="18">mdi-lightning-bolt</UiIcon>
          默认模型
        </div>
        <div class="grid grid-cols-12 gap-4">
          <UiSelect
            v-model="defaultModel"
            searchable
            class="min-w-0 col-span-12 sm:col-span-5"
            :items="modelOptions"
            item-title="title"
            item-value="value"
            label="model"
            :disabled="catalogBusy || !selectableModels.length"
          />
          <UiSelect
            v-model="defaultEffort"
            class="min-w-0 col-span-12 sm:col-span-4"
            :items="effortOptions"
            label="推理强度"
            :hint="defaultPersistentMode ? 'Persistent 模式已接管推理强度' : undefined"
            :disabled="catalogBusy || !defaultModel || defaultPersistentMode"
          />
          <div class="min-w-0 col-span-12 sm:col-span-3 flex items-end">
            <UiButton
              color="primary"
              prepend-icon="mdi-content-save"
              :loading="activeWrite?.type === 'setDefault'"
              :disabled="!defaultModel || !defaultDirty || (catalogBusy && activeWrite?.type !== 'setDefault')"
              block
              @click="saveDefault"
            >
              {{ defaultDirty ? '写入 config.toml' : '已是当前默认' }}
            </UiButton>
          </div>
          <div class="min-w-0 col-span-12 flex flex-wrap items-center gap-x-6 gap-y-2 border-t border-border/60 pt-3">
            <UiSwitch
              v-model="defaultFastMode"
              label="Fast 模式"
              :hint="defaultFastHint"
              :disabled="defaultModeDisabled"
            />
            <UiSwitch
              v-model="defaultPersistentMode"
              label="Persistent 模式"
              :hint="defaultPersistentHint"
              :disabled="defaultModeDisabled"
            />
          </div>
        </div>
      </section>

      <template v-if="models.length">
        <div class="mb-3 flex flex-wrap items-center gap-3">
          <button
            type="button"
            class="flex cursor-pointer items-center gap-1 text-sm font-medium text-muted-foreground select-none hover:text-foreground"
            :aria-expanded="modelsExpanded"
            @click="modelsExpanded = !modelsExpanded"
          >
            <UiIcon size="16">{{ modelsExpanded ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</UiIcon>
            模型列表
            <span class="font-normal"
              >（{{
                filteredModels.length === models.length ? models.length : `${filteredModels.length} / ${models.length}`
              }}）</span
            >
          </button>
          <UiInput
            v-if="modelsExpanded"
            :model-value="query"
            class="min-w-48 flex-1 sm:max-w-80"
            placeholder="搜索 slug 或名称"
            prepend-inner-icon="mdi-magnify"
            density="compact"
            hide-details
            clearable
            @update:model-value="query = $event ?? ''"
          />
          <div v-if="modelsExpanded" class="flex gap-1">
            <UiButton
              v-for="option in KIND_FILTERS"
              :key="option.value"
              size="small"
              variant="text"
              :active="kindFilter === option.value"
              @click="kindFilter = option.value"
            >
              {{ option.title }}
            </UiButton>
          </div>
        </div>

        <UiTable v-if="modelsExpanded">
          <thead>
            <tr>
              <th>模型</th>
              <th>输入</th>
              <th>上下文窗口</th>
              <th>推理档位</th>
              <th class="text-right">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="model in filteredModels" :key="model.slug">
              <td>
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-medium">{{ model.slug }}</span>
                  <UiBadge
                    v-if="model.builtin"
                    size="x-small"
                    variant="tonal"
                    :color="model.builtinModified ? 'warning' : undefined"
                  >
                    {{ model.builtinModified ? '内置 · 已定制' : '内置' }}
                  </UiBadge>
                  <UiBadge v-else size="x-small" variant="tonal" color="info">自定义</UiBadge>
                  <UiBadge
                    v-if="model.visibility && model.visibility !== 'list'"
                    size="x-small"
                    variant="tonal"
                    prepend-icon="mdi-eye-off"
                    >不在 /models 列表</UiBadge
                  >
                  <UiBadge v-if="model.supportsFast" size="x-small" variant="tonal" color="warning">Fast</UiBadge>
                  <UiBadge v-if="model.supportsPersistent" size="x-small" variant="tonal" color="success"
                    >Persistent</UiBadge
                  >
                  <UiBadge v-if="settings?.model === model.slug" size="x-small" color="primary" variant="tonal"
                    >默认</UiBadge
                  >
                </div>
                <div v-if="model.displayName || model.description" class="text-xs text-muted-foreground">
                  {{ model.displayName }}<template v-if="model.description"> · {{ model.description }}</template>
                </div>
              </td>
              <td>
                <div class="flex gap-1">
                  <UiBadge size="x-small" variant="tonal" prepend-icon="mdi-text">文本</UiBadge>
                  <UiBadge
                    v-if="model.supportsImage"
                    size="x-small"
                    variant="tonal"
                    color="primary"
                    prepend-icon="mdi-image"
                    >图片</UiBadge
                  >
                </div>
              </td>
              <td class="whitespace-nowrap">{{ formatContextWindow(model.contextWindow) }}</td>
              <td>
                <div>{{ model.defaultReasoningLevel }}</div>
                <div class="text-xs text-muted-foreground">{{ model.reasoningLevels.join(' / ') }}</div>
              </td>
              <td class="text-right whitespace-nowrap">
                <UiButton
                  v-if="canSetDefault(model)"
                  icon="mdi-star-outline"
                  size="small"
                  variant="text"
                  title="设为默认模型"
                  :loading="rowBusy(model, 'setDefault')"
                  :disabled="catalogBusy"
                  @click="setDefaultTo(model)"
                />
                <UiButton
                  v-if="model.builtinModified"
                  icon="mdi-backup-restore"
                  size="small"
                  variant="text"
                  title="恢复官方版本"
                  :loading="rowBusy(model, 'resetBuiltin')"
                  :disabled="catalogBusy"
                  @click="resetBuiltin(model)"
                />
                <UiButton
                  icon="mdi-pencil"
                  size="small"
                  variant="text"
                  title="编辑"
                  :disabled="catalogBusy"
                  @click="openModelForm(model)"
                />
                <UiButton
                  v-if="!model.builtin"
                  icon="mdi-delete"
                  size="small"
                  variant="text"
                  color="error"
                  title="删除"
                  :loading="rowBusy(model, 'delete')"
                  :disabled="catalogBusy"
                  @click="deleteModel(model)"
                />
              </td>
            </tr>
            <tr v-if="!filteredModels.length">
              <td colspan="5" class="py-6 text-center text-sm text-muted-foreground">没有匹配的模型</td>
            </tr>
          </tbody>
        </UiTable>
      </template>
      <UiAlert v-else type="info">尚未登记自定义模型。</UiAlert>

      <AppDialog
        v-model="form.visible"
        :title="form.editing ? `编辑模型：${form.slug}` : '新增模型'"
        size="lg"
        :confirm="{
          text: form.editing ? '保存修改' : '新增模型',
          icon: 'mdi-content-save',
          loading: activeWrite?.type === 'upsert',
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
    </div>
  </UiCard>
  <DraftGuard :dirty="(form.visible && formDirty) || defaultDirty" :busy="writing" />
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// 模型目录（models.json）管理面板。
// 数据来源：
// - catalogModels：models.json 的全部条目（内置复制品 builtin=true + 自定义条目）
// - builtinModels：动态获取的 Codex 内置清单（codex debug models，visibility=list 才在 Codex /models 中可见）
// 默认模型下拉 = 内置清单（list）+ 自定义条目；内置清单获取失败时退回 catalog 全量。
// 新增表单默认值（图片=开、上下文=200000、默认档位=high），
// 其余元数据由后端固定骨架生成（推理档位 low/high/max、priority=99、search_tool=false），
// 指令模板（model_messages）由后端从内置清单复制，满足 Codex 0.144+ 的硬性校验。
// 写入成功后父页面静默刷新 settings，本组件不重建，列表展开、筛选与未写入的默认模型选择保持不变。
import { computed, reactive, ref, watch } from 'vue'
import type { CodexCatalogModel, CodexSettings, SaveCodexModelCatalog } from '@/types'
import { clientConfigApi } from '@/api/clients'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'

const { showToast } = useToast()
const { askConfirm, dialog: confirmDialog } = useConfirm()

const props = defineProps<{ settings: CodexSettings | null; blocked?: boolean }>()
const emit = defineEmits<{ saved: []; busy: [busy: boolean] }>()

const models = computed(() => props.settings?.catalogModels ?? [])

const PERSISTENT_EFFORT = 'persistent'
const isFastServiceTier = (tier?: string) => {
  const normalized = (tier ?? '').trim().toLowerCase()
  return normalized === 'fast' || normalized === 'priority'
}

const defaultModel = ref('')
const defaultEffort = ref('')
const defaultFastMode = ref(false)
const defaultPersistentMode = ref(false)
const savedDefault = reactive({ model: '', effort: '', fastMode: false, persistentMode: false })
type CatalogRowAction = 'setDefault' | 'resetBuiltin' | 'delete'
type CatalogWrite =
  | { type: 'upsert' | 'setDefault' | 'syncBuiltin' }
  | { type: 'row'; action: CatalogRowAction; slug: string }
const activeWrite = ref<CatalogWrite>()
const writing = computed(() => activeWrite.value !== undefined)

watch(writing, value => emit('busy', value), { flush: 'sync' })
const catalogBusy = computed(() => writing.value || props.blocked)
function reportWriteError(error: unknown, operation: string) {
  const committed = error instanceof ApiError && error.committed
  if (committed) {
    closeForm()
    emit('saved')
  }
  showToast(
    (committed ? '模型设置已写入，请核对。' : operation + '。') + apiErrorText(error),
    committed ? 'warning' : 'error'
  )
}

// 模型列表默认折叠，点击“模型列表”展开/收起。
const modelsExpanded = ref(false)
const query = ref('')
const kindFilter = ref<'all' | 'builtin' | 'custom'>('all')
const KIND_FILTERS = [
  { title: '全部', value: 'all' },
  { title: '内置', value: 'builtin' },
  { title: '自定义', value: 'custom' }
] as const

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

const filteredModels = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return models.value.filter(model => {
    if (kindFilter.value === 'builtin' && !model.builtin) return false
    if (kindFilter.value === 'custom' && model.builtin) return false
    if (!keyword) return true
    return model.slug.toLowerCase().includes(keyword) || model.displayName.toLowerCase().includes(keyword)
  })
})

// 默认模型下拉数据源：内置（visibility=list）优先取 models.json 中的定制版本，自定义条目去重追加；
// 内置清单不可用时退回 catalog 全量（含内置复制品），保证下拉可用。
const selectableModels = computed<CodexCatalogModel[]>(() => {
  const catalogBySlug = new Map(models.value.map(model => [model.slug, model]))
  const builtinList = (props.settings?.builtinModels ?? [])
    .filter(model => model.visibility === 'list')
    .map(model => catalogBySlug.get(model.slug) ?? model)
  const seen = new Set(builtinList.map(model => model.slug))
  const extra = builtinList.length
    ? models.value.filter(model => !model.builtin && !seen.has(model.slug))
    : models.value.filter(model => !seen.has(model.slug))
  return [...builtinList, ...extra].sort((a, b) => a.slug.localeCompare(b.slug))
})

const modelOptions = computed(() =>
  selectableModels.value.map(model => ({
    title: model.displayName ? `${model.slug}（${model.displayName}）` : model.slug,
    value: model.slug
  }))
)

const selectedDefaultModel = computed(() => selectableModels.value.find(model => model.slug === defaultModel.value))

const effortOptions = computed(() => [
  { title: '跟随模型默认', value: '' },
  ...(selectedDefaultModel.value?.reasoningLevels ?? [])
    .filter(level => level !== PERSISTENT_EFFORT)
    .map(level => ({ title: level, value: level }))
])

const defaultFastSupported = computed(() => !!selectedDefaultModel.value?.supportsFast)
const defaultPersistentSupported = computed(() => !!selectedDefaultModel.value?.supportsPersistent)
const defaultModeDisabled = computed(() => catalogBusy.value || !defaultModel.value)
const defaultFastHint = computed(() => {
  if (!defaultModel.value) return ''
  if (defaultFastMode.value && !defaultFastSupported.value) return '保存时同步为该模型启用 Fast'
  return 'service_tier = fast'
})
const defaultPersistentHint = computed(() => {
  if (!defaultModel.value) return ''
  if (defaultPersistentMode.value && !defaultPersistentSupported.value) return '保存时同步为该模型启用 Persistent'
  return 'model_reasoning_effort = persistent'
})

const defaultDirty = computed(
  () =>
    defaultModel.value !== savedDefault.model ||
    defaultFastMode.value !== savedDefault.fastMode ||
    defaultPersistentMode.value !== savedDefault.persistentMode ||
    (!defaultPersistentMode.value && defaultEffort.value !== savedDefault.effort)
)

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

watch(defaultModel, slug => {
  const model = selectableModels.value.find(item => item.slug === slug)
  if (!model) return
  if (defaultEffort.value && !model.reasoningLevels.includes(defaultEffort.value)) {
    defaultEffort.value = ''
  }
  if (!model.supportsFast) {
    defaultFastMode.value = false
  }
  if (!model.supportsPersistent) {
    defaultPersistentMode.value = false
  }
})

// 只在 config.toml 的默认模型、推理强度或服务层级变化时回填下拉，避免其它写入覆盖尚未写入的选择。
watch(
  [
    () => props.settings?.model ?? '',
    () => props.settings?.modelReasoningEffort ?? '',
    () => props.settings?.serviceTier ?? '',
    selectableModels
  ],
  ([model, effort, serviceTier]) => {
    if (!props.settings) return
    const preserveDraft = defaultDirty.value
    const current = selectableModels.value.find(item => item.slug === model)
    savedDefault.model = current ? model : ''
    savedDefault.persistentMode = effort === PERSISTENT_EFFORT
    savedDefault.effort = effort !== PERSISTENT_EFFORT && current?.reasoningLevels.includes(effort) ? effort : ''
    savedDefault.fastMode = isFastServiceTier(serviceTier)
    if (preserveDraft) return
    defaultModel.value = savedDefault.model
    defaultEffort.value = savedDefault.effort
    defaultFastMode.value = savedDefault.fastMode
    defaultPersistentMode.value = savedDefault.persistentMode
  },
  { immediate: true }
)

const canSetDefault = (model: CodexCatalogModel) =>
  props.settings?.model !== model.slug && selectableModels.value.some(item => item.slug === model.slug)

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

const writeErrors: Record<SaveCodexModelCatalog['action'], string> = {
  upsert: '保存模型失败',
  setDefault: '写入默认模型失败',
  resetBuiltin: '恢复官方版本失败',
  syncBuiltin: '同步内置模型失败',
  delete: '删除模型失败'
}
async function writeCatalog(
  operation: CatalogWrite,
  payload: SaveCodexModelCatalog,
  message: string,
  afterWrite?: () => void
) {
  if (catalogBusy.value) return
  activeWrite.value = operation
  try {
    await clientConfigApi.saveCodexModelCatalog(payload)
    showToast(message, 'success')
    afterWrite?.()
    emit('saved')
  } catch (error) {
    reportWriteError(error, writeErrors[payload.action])
  } finally {
    activeWrite.value = undefined
  }
}
const saveModel = () =>
  writeCatalog(
    { type: 'upsert' },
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
    form.editing ? `已保存 ${form.slug}` : `已新增 ${form.slug}`,
    closeForm
  )

const writeDefault = (
  slug: string,
  effort: string,
  fastMode: boolean,
  persistentMode: boolean,
  operation: CatalogWrite = { type: 'setDefault' }
) => {
  const payload: SaveCodexModelCatalog = {
    action: 'setDefault',
    slug,
    revision: props.settings?.catalogRevision ?? ''
  }
  const effectiveEffort = persistentMode ? PERSISTENT_EFFORT : effort
  if (effectiveEffort) {
    payload.reasoningEffort = effectiveEffort
  } else if (props.settings?.modelReasoningEffort) {
    payload.clearReasoningEffort = true
  }
  if (fastMode) {
    payload.serviceTier = 'fast'
  } else if (isFastServiceTier(props.settings?.serviceTier)) {
    payload.clearServiceTier = true
  }
  return writeCatalog(operation, payload, `默认模型已设为 ${slug}`)
}

const saveDefault = () => {
  if (defaultModel.value) {
    return writeDefault(defaultModel.value, defaultEffort.value, defaultFastMode.value, defaultPersistentMode.value)
  }
}

function rowBusy(model: CodexCatalogModel, action: CatalogRowAction) {
  const current = activeWrite.value
  return current?.type === 'row' && current.slug === model.slug && current.action === action
}

const setDefaultTo = (model: CodexCatalogModel) => {
  const persistentMode = savedDefault.persistentMode && model.supportsPersistent
  const effort = !persistentMode && model.reasoningLevels.includes(savedDefault.effort) ? savedDefault.effort : ''
  const fastMode = savedDefault.fastMode && model.supportsFast
  return writeDefault(model.slug, effort, fastMode, persistentMode, {
    type: 'row',
    slug: model.slug,
    action: 'setDefault'
  })
}

const resetBuiltin = (model: CodexCatalogModel) => {
  const revision = props.settings?.catalogRevision ?? ''
  askConfirm({
    message: `把“${model.slug}”恢复为 Codex 官方版本？你对它的修改会被覆盖，之后随官方更新。`,
    confirmText: '恢复',
    action: () =>
      writeCatalog(
        { type: 'row', slug: model.slug, action: 'resetBuiltin' },
        { action: 'resetBuiltin', slug: model.slug, revision },
        `${model.slug} 已恢复官方版本`
      )
  })
}

const syncBuiltin = () =>
  writeCatalog(
    { type: 'syncBuiltin' },
    {
      revision: props.settings?.catalogRevision ?? '',
      action: 'syncBuiltin',
      slug: ''
    },
    '已同步内置模型清单'
  )

const deleteModel = (model: CodexCatalogModel) => {
  const revision = props.settings?.catalogRevision ?? ''
  askConfirm({
    message: `删除模型“${model.slug}”？若目录删空将自动回退 config.toml 的模型目录配置。`,
    confirmText: '删除',
    action: () =>
      writeCatalog(
        { type: 'row', slug: model.slug, action: 'delete' },
        { action: 'delete', slug: model.slug, revision },
        `已删除 ${model.slug}`,
        () => {
          if (form.visible && form.editing && form.slug === model.slug) closeForm()
        }
      )
  })
}

const formatContextWindow = (value: number) => {
  if (value >= 1048576 && value % 1048576 === 0) return `${value / 1048576}M`
  if (value >= 1000000 && value % 1000000 === 0) return `${value / 1000000}M`
  if (value >= 1000 && value % 1000 === 0) return `${value / 1000}K`
  return value.toLocaleString()
}
</script>
