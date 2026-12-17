<template>
  <AppDialog
    :model-value="modelValue"
    title="复盘与群聊设置"
    :busy="busy"
    :confirm="{ text: '保存复盘与群聊设置', color: '', loading: busy, disabled: !draft || !dirty || reloadRequired }"
    @update:model-value="close"
    @confirm="requestSave"
  >
    <div v-if="error" role="alert" class="mb-4 flex flex-wrap items-center gap-3 text-destructive">
      <p class="flex-1">{{ error }}</p>
      <UiButton v-if="reloadRequired" size="small" variant="outlined" :disabled="busy" @click="reloadEffectiveSettings">
        重新读取设置
      </UiButton>
    </div>
    <fieldset v-if="draft" :disabled="busy || reloadRequired" class="space-y-6">
      <UiSelect
        v-model="draft.fallbackProtocol"
        :items="protocols"
        :disabled="busy"
        label="无来源任务的入口协议"
        hint="优先沿用会话或模型历史的入口。仅在来源缺失或并列时使用此选择；留空会报错。"
      />
      <section class="space-y-3">
        <h3 class="font-semibold">对话复盘</h3>
        <label class="flex items-center gap-2"
          ><input v-model="draft.review.autoEnabled" type="checkbox" class="size-4 accent-primary" />
          自动复盘已结束的会话</label
        >
        <p class="text-sm text-muted-foreground">自动生成会话复盘，会产生模型用量。</p>
        <UiInput v-model="draft.review.model" label="用户画像模型" placeholder="留空自动选择" />
      </section>
      <section class="space-y-3 border-t border-border pt-4">
        <h3 class="font-semibold">主人不在家</h3>
        <label class="flex items-center gap-2"
          ><input v-model="draft.groupChat.enabled" type="checkbox" class="size-4 accent-primary" /> 启用群聊</label
        >
        <p class="text-sm text-muted-foreground">让成员根据与你的经历自动聊天，会产生模型用量。</p>
        <label class="flex items-center gap-2"
          ><input v-model="draft.groupChat.timedSpeech" type="checkbox" class="size-4 accent-primary" /> 定时发言</label
        >
        <div class="grid gap-3 sm:grid-cols-2">
          <UiInput
            v-model.number="draft.groupChat.intervalMinutes"
            type="number"
            min="5"
            max="1440"
            label="发言间隔（分钟）"
          />
          <UiInput
            v-model.number="draft.groupChat.dailyCallLimit"
            type="number"
            min="1"
            max="1000"
            label="每日群聊调用上限"
          />
        </div>
        <p class="text-sm text-muted-foreground">上限包含发言和配图调用，不包含工作日记、人设与头像生成。</p>
        <p v-if="status" class="text-sm">
          今日群聊调用 {{ status.today.chatCalls }} 次 · 日记等后台调用 {{ status.today.backgroundCalls }} 次 · 已收录
          {{ status.sessions }} 段会话
        </p>
        <slot name="jobs"></slot>
      </section>
      <section class="space-y-3 border-t border-border pt-4">
        <h3 class="font-semibold text-destructive">{{ scope === 'chat' ? '清空群聊数据' : '清空复盘数据' }}</h3>
        <p class="text-sm text-muted-foreground">
          {{
            scope === 'chat'
              ? '永久删除群聊消息、成员、人设和图片，保留会话记录、复盘报告、提问画像和工作日记。'
              : '永久删除本功能收录的会话记录、复盘报告、提问画像和工作日记，保留群聊内容。'
          }}每日调用计数与功能开关保留，删除后无法恢复。
        </p>
        <UiInput v-model="confirmation" :label="scope === 'chat' ? '输入「清空群聊」' : '输入「清空素材」'" />
        <UiButton color="error" variant="outlined" :disabled="confirmation !== clearText" @click="requestClear">{{
          clearText
        }}</UiButton>
      </section>
    </fieldset>
  </AppDialog>
  <ConfirmDialog v-bind="confirmDialog" />
  <DraftGuard guard-updates :dirty="modelValue && dirty && !reloadRequired" :busy="busy" />
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useAuthStore } from '@/shared/stores/auth'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { insightsSettings } from '@/features/insights/settings/service'
import type { InsightsSettings, InsightsStatus } from '@/types/insights'
const protocols = [
  { title: '留空，要求明确来源', value: '' },
  ...['messages', 'responses', 'chat', 'gemini'].map(value => ({ title: value, value }))
]
const props = defineProps<{ modelValue: boolean; scope: 'materials' | 'chat' }>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean]; changed: []; cleared: [] }>()
const auth = useAuthStore()
const draft = ref<InsightsSettings>()
const baseline = ref<InsightsSettings>()
const status = ref<InsightsStatus>()
const error = ref('')
const confirmation = ref('')
const busy = ref(false)
const reloadRequired = ref(false)
const saveWarning = ref('')
const clearText = computed(() => (props.scope === 'chat' ? '清空群聊' : '清空素材'))
const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
const { askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const { showToast } = useToast()
const reads = useLatestLoad()

function applyLoaded(settings: InsightsSettings, usage: InsightsStatus) {
  draft.value = window.structuredClone(settings)
  baseline.value = settings
  status.value = usage
  reloadRequired.value = false
  markSaved()
}

function reloadEffectiveSettings() {
  if (!props.modelValue || !auth.isAuthenticated) return
  const warning = saveWarning.value
  return reads.run(
    signal => Promise.all([insightsSettings.get(signal), insightsSettings.status(signal)]),
    ([settings, usage]) => {
      applyLoaded(settings, usage)
      error.value = warning
      saveWarning.value = ''
      emit('changed')
    },
    err => {
      error.value = warning ? `${warning}；重新读取生效设置失败：${apiErrorText(err)}` : apiErrorText(err)
    }
  )
}

watch(
  () => [props.modelValue, auth.generation] as const,
  async ([open]) => {
    reads.invalidate()
    draft.value = undefined
    baseline.value = undefined
    status.value = undefined
    error.value = ''
    confirmation.value = ''
    reloadRequired.value = false
    saveWarning.value = ''
    busy.value = false
    cancelConfirm()
    if (!open || !auth.isAuthenticated) return
    return reads.run(
      signal => Promise.all([insightsSettings.get(signal), insightsSettings.status(signal)]),
      ([settings, usage]) => {
        applyLoaded(settings, usage)
      },
      err => {
        error.value = apiErrorText(err)
      }
    )
  },
  { immediate: true }
)

function close(open: boolean) {
  if (open || !dirty.value || reloadRequired.value) {
    emit('update:modelValue', open)
    return
  }
  askConfirm({
    message: '设置尚未保存，放弃修改并关闭吗？',
    confirmText: '放弃修改',
    action: () => emit('update:modelValue', false)
  })
}
function requestSave() {
  if (!draft.value || !baseline.value || reloadRequired.value) return
  const enablingReview = !baseline.value.review.autoEnabled && draft.value.review.autoEnabled
  const enablingChat = !baseline.value.groupChat.enabled && draft.value.groupChat.enabled
  if (!enablingReview && !enablingChat) {
    void save()
    return
  }
  askConfirm({
    title: enablingChat ? '开启模型群聊' : '开启自动复盘',
    message: [
      '开启后，会将相关会话内容发送给模型处理，并产生调用用量。',
      enablingReview ? '符合条件的已结束会话会自动生成复盘报告。' : '',
      enablingChat ? '群聊会生成工作日记、成员资料和聊天内容，并补充最近 7 天内最多 20 段已结束会话的日记。' : '',
      '保存并开启吗？'
    ]
      .filter(Boolean)
      .join(''),
    confirmText: '保存并启用',
    confirmColor: 'primary',
    action: save
  })
}
async function save() {
  if (busy.value || reloadRequired.value) return
  if (!draft.value) return
  busy.value = true
  error.value = ''
  saveWarning.value = ''
  const generation = auth.generation
  let needsReload = false
  try {
    const saved = await insightsSettings.save(draft.value)
    if (generation !== auth.generation) return
    draft.value = window.structuredClone(saved)
    baseline.value = saved
    reloadRequired.value = false
    markSaved()
    showToast('设置已保存', 'success')
    emit('changed')
  } catch (err) {
    if (generation !== auth.generation) return
    if (err instanceof ApiError && err.committed) {
      reloadRequired.value = true
      saveWarning.value = apiErrorText(err)
      error.value = saveWarning.value
      needsReload = true
    } else if (!(err instanceof ApiError) || err.code === 'INVALID_RESPONSE') {
      reloadRequired.value = true
      saveWarning.value = '无法确认保存结果，请重新读取设置并核对自动复盘和群聊开关。' + apiErrorText(err)
      error.value = saveWarning.value
    } else {
      error.value = apiErrorText(err)
    }
  } finally {
    if (generation === auth.generation) busy.value = false
  }
  if (needsReload && generation === auth.generation) {
    await reloadEffectiveSettings()
  }
}
function requestClear() {
  askConfirm({
    title: clearText.value,
    message: `确定${clearText.value}？这将永久删除上述范围的数据，无法恢复。运行中的任务会阻止清空。`,
    confirmText: '永久清空',
    action: async () => {
      busy.value = true
      error.value = ''
      const generation = auth.generation
      try {
        await insightsSettings.clear(props.scope, confirmation.value)
        if (generation !== auth.generation) return
        confirmation.value = ''
        showToast('已清空', 'success')
        emit('cleared')
      } catch (err) {
        if (generation === auth.generation) error.value = apiErrorText(err)
      } finally {
        busy.value = false
      }
    }
  })
}
</script>
