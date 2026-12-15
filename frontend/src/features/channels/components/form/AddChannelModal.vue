<template>
  <UiDialog
    :model-value="show"
    max-width="900"
    custom-title
    :persistent="saving"
    @update:model-value="
      value => {
        if (!value) requestClose()
      }
    "
  >
    <UiCard class="dialog-card-shell">
      <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center gap-3 dialog-card-header">
        <div
          class="inline-flex size-10 shrink-0 items-center justify-center rounded-control bg-primary/12 text-primary dialog-header-avatar"
        >
          <UiIcon size="20">{{ isEditing ? 'mdi-pencil' : 'mdi-plus' }}</UiIcon>
        </div>
        <div class="grow">
          <DialogTitle as="h2" class="text-lg font-bold">
            {{
              isEditing
                ? '编辑渠道'
                : isCopying
                  ? '克隆渠道'
                  : draftPreset === 'vision'
                    ? '添加图片理解渠道'
                    : '添加新渠道'
            }}
          </DialogTitle>
          <div class="text-sm text-muted-foreground dialog-card-subtitle">
            {{
              draftPreset === 'vision'
                ? '跨协议共享图片理解池 · 粘贴地址和密钥快速创建'
                : `${entryLabel} 入口 · ${isQuickMode && !isEditing && !isCopying ? '快速创建' : '连接信息、模型映射与渠道策略'}`
            }}
          </div>
        </div>
        <div class="flex items-center gap-2 header-actions">
          <UiButton
            v-if="!isEditing && !isCopying && isPresetProtocol(channelType)"
            variant="tonal"
            size="small"
            :disabled="saving"
            :aria-expanded="editor.providerDrawerOpen.value"
            @click="editor.providerDrawerOpen.value = true"
          >
            常见渠道商
          </UiButton>
          <!-- 模式切换按钮（仅在添加模式显示） -->
          <UiButton
            v-if="!isEditing && !isCopying"
            variant="outlined"
            size="small"
            class="mode-toggle-btn"
            :disabled="saving"
            @click="toggleMode"
          >
            <UiIcon start size="16">{{ isQuickMode ? 'mdi-form-textbox' : 'mdi-lightning-bolt' }}</UiIcon>
            {{ isQuickMode ? '详细配置' : '快速添加' }}
          </UiButton>
          <UiButton
            icon
            size="small"
            variant="text"
            class="header-action-btn"
            title="关闭"
            aria-label="关闭渠道配置"
            :disabled="saving"
            @click="requestClose()"
          >
            <UiIcon size="18">mdi-close</UiIcon>
          </UiButton>
        </div>
      </div>

      <div class="p-4 dialog-card-body">
        <fieldset :disabled="saving" :inert="saving" class="agent-config-editor">
          <template v-if="canSelectProtocol">
            <p v-if="isCopying" class="text-sm text-muted-foreground mb-4">
              从 {{ copySourceLabel }} 的“{{ copySource?.name }}”创建新渠道，可修改连接信息、分组与模型配置。
            </p>
            <UiSelect
              :model-value="channelType"
              label="目标协议"
              :items="protocolOptions"
              class="mb-4"
              @update:model-value="selectTargetProtocol"
            />
            <UiAlert v-if="isCopying && channelType !== (copySourceType ?? channelType)" type="info" class="mb-4">
              请确认供应商支持所选上游服务类型和模型。跨协议复制已重新初始化专属策略，并移除转发到原协议其他渠道的模型映射。
            </UiAlert>
          </template>
          <!-- 两种模式共用同一个草稿与表单引用 -->
          <ChannelQuickForm v-if="!isEditing && !isCopying && isQuickMode" :editor="editor" />
          <ChannelDetailedForm v-else :editor="editor" />
        </fieldset>
      </div>

      <div class="flex flex-wrap items-center gap-2 px-4 py-3 dialog-card-actions">
        <UiButton
          v-if="isEditing || isCopying || !isQuickMode"
          variant="outlined"
          size="small"
          prepend-icon="mdi-test-tube"
          :loading="editor.fetchingModels.value"
          :disabled="saving || editor.fetchingModels.value || !editor.form.baseUrl"
          @click="editor.fetchTargetModels(true)"
        >
          探测模型
        </UiButton>
        <span
          v-if="!isQuickMode && (fetchModelsError || probeResult)"
          class="text-xs"
          :class="fetchModelsError ? 'text-destructive' : 'text-muted-foreground'"
          role="status"
          >{{ fetchModelsError || probeResult }}</span
        >
        <span class="flex-1"></span>
        <UiButton variant="outlined" :disabled="saving" @click="requestClose()"> 取消 </UiButton>
        <UiButton
          v-if="!isEditing && !isCopying && isQuickMode"
          color="primary"
          variant="elevated"
          :disabled="!isQuickFormValid || saving"
          :loading="saving"
          prepend-icon="mdi-check"
          @click="handleQuickSubmit"
        >
          创建渠道
        </UiButton>
        <UiButton
          v-else
          color="primary"
          variant="elevated"
          :disabled="saving"
          :loading="saving"
          prepend-icon="mdi-check"
          @click="handleSubmit"
        >
          {{ isEditing ? '更新渠道' : isCopying ? '确认复制' : '创建渠道' }}
        </UiButton>
      </div>
      <ChannelProviderDrawer
        v-model="editor.providerDrawerOpen.value"
        :channel-type="channelType"
        @select="chooseProvider"
      />
    </UiCard>
  </UiDialog>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import { DialogTitle } from 'reka-ui'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
// 渠道弹窗入口：保持公开事件，编排逻辑与两种表单分别维护。
import type { Channel } from '@/types'
import { computed, onMounted, onUnmounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { findNavigation } from '@/router/navigation'
import { API_TABS, API_TAB_LABELS, type ApiTab } from '@/features/channels/services/channel-api'
import { isPresetProtocol, type ChannelPreset } from '@/features/channels/utils/channelPresets'
import { useChannelModal } from '@/features/channels/composables/useChannelModal'
import type { ChannelDraftPreset } from '@/features/channels/utils/channelDraftPreset'
import ChannelQuickForm from '@/features/channels/components/form/ChannelQuickForm.vue'
import ChannelDetailedForm from '@/features/channels/components/form/ChannelDetailedForm.vue'
import ChannelProviderDrawer from '@/features/channels/components/form/ChannelProviderDrawer.vue'

interface Props {
  show: boolean
  saving?: boolean
  channel?: Channel | null
  copySource?: Channel | null
  copySourceType?: ApiTab
  channelType?: ApiTab
  initialPoolId?: string
  allowProtocolChange?: boolean
  draftPreset?: ChannelDraftPreset | null
}

const props = withDefaults(defineProps<Props>(), {
  channelType: 'messages',
  initialPoolId: 'default'
})

const emit = defineEmits<{
  'update:show': [value: boolean]
  'update:channelType': [value: ApiTab]
  save: [channel: Omit<Channel, 'id' | 'index' | 'latency'>, options?: { isQuickAdd?: boolean }]
}>()

const editor = useChannelModal(props, emit)
const entryLabel = computed(() => findNavigation(`/channels/${props.channelType}`)?.label)
const isCopying = computed(() => !!props.copySource)
const canSelectProtocol = computed(() => !props.channel && (isCopying.value || props.allowProtocolChange))
const copySourceLabel = computed(() => API_TAB_LABELS[props.copySourceType ?? props.channelType])
const protocolOptions = API_TABS.map(value => ({ title: API_TAB_LABELS[value], value }))
const selectTargetProtocol = (value: ApiTab) => {
  if (canSelectProtocol.value && !props.saving && API_TABS.includes(value)) emit('update:channelType', value)
}
const {
  isEditing,
  isQuickMode,
  toggleMode,
  isQuickFormValid,
  handleQuickSubmit,
  handleSubmit,
  handleCancel,
  form,
  quickInput,
  detectedBaseUrls
} = editor

const { probeResult, fetchModelsError } = editor
const { askConfirm, dialog: confirmDialog } = useConfirm()
const { dirty, markSaved } = useDraftSnapshot(() => [
  props.channelType,
  form,
  quickInput.value,
  editor.quickChannelName.value,
  editor.baseUrlsText.value,
  editor.newApiKey.value
])
watch(
  () => props.show,
  visible => {
    if (visible) markSaved()
  },
  { immediate: true, flush: 'post' }
)

function chooseProvider(preset: ChannelPreset) {
  const apply = () => editor.applyProviderPreset(preset)
  if (!form.baseUrl && !detectedBaseUrls.value.length) return apply()
  askConfirm({
    title: '更换渠道商',
    confirmText: '替换地址',
    message: `使用 ${preset.name} 将替换当前地址、官网与上游协议，保留密钥和分组。请核对密钥是否属于该渠道商。`,
    action: apply
  })
}

function requestClose() {
  if (props.saving) return
  if (editor.providerDrawerOpen.value) {
    editor.providerDrawerOpen.value = false
    return
  }
  if (!dirty.value) return handleCancel()
  askConfirm({
    title: '放弃渠道修改',
    confirmText: '放弃修改',
    message: '关闭将丢弃本次编辑中各协议的未保存内容。',
    action: handleCancel
  })
}

const router = useRouter()
function beforeUnload(event: BeforeUnloadEvent) {
  if (props.show && (dirty.value || props.saving)) event.preventDefault()
}
let removeGuard: (() => void) | undefined
onMounted(() => {
  window.addEventListener('beforeunload', beforeUnload)
  // 全局编辑器在 RouterView 外，路由切换时保留草稿并阻止正在进行的写入被打断。
  removeGuard = router.beforeEach(() => !props.show || !props.saving)
})
onUnmounted(() => {
  window.removeEventListener('beforeunload', beforeUnload)
  removeGuard?.()
})
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
