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
          @click="editor?.openModelForm()"
          >新增模型</UiButton
        >
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5">
      <UiAlert v-if="settings?.externalCatalog" type="warning" class="mb-4">
        Codex 正在使用其他目录：<span class="break-all">{{ settings.modelCatalogJson }}</span
        >。下方列表只读。 如需使用本页目录，请先在 config.toml 中移除 model_catalog_json，再刷新本页。
      </UiAlert>
      <UiAlert v-else-if="settings?.catalogModels.length && !settings.modelCatalogJson" type="warning" class="mb-4">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span>模型目录已保存，但尚未启用。启用后 Codex 将使用这份目录，默认模型不变。</span>
          <UiButton
            color="primary"
            size="small"
            :loading="activeWrite?.type === 'enableCatalog'"
            :disabled="catalogBusy"
            @click="enableCatalog"
          >
            启用目录
          </UiButton>
        </div>
      </UiAlert>
      <UiAlert
        v-else-if="settings?.modelCatalogJson && !settings.modelsError && !settings.catalogModels.length"
        type="warning"
        class="mb-4"
      >
        config.toml 引用的模型目录不存在或为空，请添加模型或检查 models.json。
      </UiAlert>
      <UiAlert v-else-if="settings?.catalogModels.length" type="success" class="mb-4">
        已在 config.toml 中启用模型目录。修改后请重启 Codex。
      </UiAlert>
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

      <CodexDefaultModel
        ref="defaultEditor"
        :saved="savedDefault"
        :models="selectableModels"
        :busy="catalogBusy"
        :saving="activeWrite?.type === 'setDefault'"
        @save="writeDefault"
      />
      <UiAlert v-if="missingConfiguredModel" type="info" class="mb-4">
        当前 config.toml 中的默认模型
        <strong>{{ missingConfiguredModel }}</strong> 不在可选列表中，可将其新增到模型目录或改选上方模型。
      </UiAlert>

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
            <span class="font-normal">（{{ modelListSummary }}）</span>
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
                  @click="editor?.openModelForm(model)"
                />
                <UiButton
                  v-if="!model.builtin"
                  prepend-icon="mdi-delete"
                  size="small"
                  variant="tonal"
                  color="error"
                  :aria-label="`删除模型 ${model.slug}`"
                  title="删除自定义模型"
                  :loading="rowBusy(model, 'delete')"
                  :disabled="catalogBusy"
                  @click="deleteModel(model)"
                >
                  删除
                </UiButton>
              </td>
            </tr>
            <tr v-if="!filteredModels.length">
              <td colspan="5" class="py-6 text-center text-sm text-muted-foreground">没有匹配的模型</td>
            </tr>
          </tbody>
        </UiTable>
      </template>
      <UiAlert v-else type="info">暂无可展示的模型，可新增自定义模型或检查 Codex CLI 安装状态。</UiAlert>

      <CodexModelEditor ref="editor" :settings="settings" :saving="activeWrite?.type === 'upsert'" @save="saveModel" />
    </div>
  </UiCard>
  <DraftGuard :dirty="!!defaultEditor?.dirty || !!editor?.dirty" :busy="writing" />
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { computed, ref, watch } from 'vue'
import type { CodexCatalogModel, CodexSettings, SaveCodexModelCatalog } from '@/types'
import { clientConfigApi } from '@/api/clients'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import {
  PERSISTENT_EFFORT,
  formatContextWindow,
  mergeCodexDisplayModels,
  type CodexDefaultSelection
} from '@/features/clients/utils/codexCatalog'
import CodexModelEditor from '@/features/clients/components/CodexModelEditor.vue'
import CodexDefaultModel from '@/features/clients/components/CodexDefaultModel.vue'

const editor = ref<InstanceType<typeof CodexModelEditor>>()
const defaultEditor = ref<InstanceType<typeof CodexDefaultModel>>()

const { showToast } = useToast()
const { askConfirm, dialog: confirmDialog } = useConfirm()

const props = defineProps<{ settings: CodexSettings | null; blocked?: boolean }>()
const emit = defineEmits<{ saved: []; busy: [busy: boolean] }>()

const models = computed(() => mergeCodexDisplayModels(props.settings?.catalogModels, props.settings?.builtinModels))

const isFastServiceTier = (tier?: string) => {
  const normalized = (tier ?? '').trim().toLowerCase()
  return normalized === 'fast' || normalized === 'priority'
}

type CatalogRowAction = 'setDefault' | 'resetBuiltin' | 'delete'
type CatalogWrite =
  | { type: 'upsert' | 'setDefault' | 'syncBuiltin' | 'enableCatalog' }
  | { type: 'row'; action: CatalogRowAction; slug: string }
const activeWrite = ref<CatalogWrite>()
const writing = computed(() => activeWrite.value !== undefined)

watch(writing, value => emit('busy', value), { flush: 'sync' })
const catalogBusy = computed(() => writing.value || props.blocked || !props.settings || props.settings.externalCatalog)
function reportWriteError(error: unknown, operation: string) {
  const committed = error instanceof ApiError && error.committed
  if (committed) {
    editor.value?.closeForm()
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

const filteredModels = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return models.value.filter(model => {
    if (kindFilter.value === 'builtin' && !model.builtin) return false
    if (kindFilter.value === 'custom' && model.builtin) return false
    if (!keyword) return true
    return model.slug.toLowerCase().includes(keyword) || model.displayName.toLowerCase().includes(keyword)
  })
})

const modelListSummary = computed(() => {
  const total = models.value.length
  const shown = filteredModels.value.length
  if (shown !== total) return `${shown} / ${total}`
  const builtinCount = models.value.filter(model => model.builtin).length
  const customCount = total - builtinCount
  return `${total} · 内置 ${builtinCount} / 自定义 ${customCount}`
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

const missingConfiguredModel = computed(() => {
  const configured = props.settings?.model?.trim() ?? ''
  if (!configured) return ''
  return selectableModels.value.some(item => item.slug === configured) ? '' : configured
})

const savedDefault = computed<CodexDefaultSelection>(() => {
  const current = selectableModels.value.find(item => item.slug === props.settings?.model)
  const effort = props.settings?.modelReasoningEffort ?? ''
  return {
    model: current?.slug ?? '',
    persistentMode: effort === PERSISTENT_EFFORT,
    effort: effort !== PERSISTENT_EFFORT && current?.reasoningLevels.includes(effort) ? effort : '',
    fastMode: isFastServiceTier(props.settings?.serviceTier)
  }
})

const canSetDefault = (model: CodexCatalogModel) =>
  props.settings?.model !== model.slug && selectableModels.value.some(item => item.slug === model.slug)

const writeErrors: Record<SaveCodexModelCatalog['action'], string> = {
  upsert: '保存模型失败',
  setDefault: '写入默认模型失败',
  resetBuiltin: '恢复官方版本失败',
  syncBuiltin: '同步内置模型失败',
  enableCatalog: '启用模型目录失败',
  delete: '删除模型失败'
}

function enableCatalog() {
  return writeCatalog(
    { type: 'enableCatalog' },
    { action: 'enableCatalog', revision: props.settings?.catalogRevision ?? '', slug: '' },
    '已启用模型目录'
  )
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
    showToast(`${message}，请重启 Codex。`, 'success')
    afterWrite?.()
    emit('saved')
  } catch (error) {
    reportWriteError(error, writeErrors[payload.action])
  } finally {
    activeWrite.value = undefined
  }
}

function saveModel(payload: SaveCodexModelCatalog, message: string) {
  return writeCatalog({ type: 'upsert' }, payload, message, () => editor.value?.closeForm())
}

const writeDefault = (
  { model: slug, effort, fastMode, persistentMode }: CodexDefaultSelection,
  operation: CatalogWrite = { type: 'setDefault' }
) => {
  if (!slug) return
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

function rowBusy(model: CodexCatalogModel, action: CatalogRowAction) {
  const current = activeWrite.value
  return current?.type === 'row' && current.slug === model.slug && current.action === action
}

const setDefaultTo = (model: CodexCatalogModel) => {
  // 列表快捷操作只继承已保存的选项，不能顺带写入上方的未保存草稿。
  const saved = savedDefault.value
  const persistentMode = saved.persistentMode && model.supportsPersistent
  const effort = !persistentMode && model.reasoningLevels.includes(saved.effort) ? saved.effort : ''
  const fastMode = saved.fastMode && model.supportsFast
  return writeDefault(
    { model: model.slug, effort, fastMode, persistentMode },
    { type: 'row', slug: model.slug, action: 'setDefault' }
  )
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
        () => editor.value?.closeIfEditing(model.slug)
      )
  })
}
</script>
