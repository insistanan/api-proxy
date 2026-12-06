<template>
  <AppDialog :model-value="modelValue" title="复盘与群聊设置" :busy="busy" @update:model-value="close">
    <p v-if="error" role="alert" class="mb-4 text-destructive">{{ error }}</p>
    <fieldset v-if="draft" :disabled="busy" class="space-y-6">
      <section class="space-y-3">
        <h3 class="font-semibold">对话复盘</h3>
        <label class="flex items-center gap-2"><input v-model="draft.review.autoEnabled" type="checkbox" class="size-4 accent-primary" /> 自动复盘已结束的会话</label>
        <p class="text-sm text-muted-foreground">至少 5 条主人输入，每段会话自动执行一次；模型调用会产生用量。</p>
        <UiInput v-model="draft.review.model" label="复盘模型" placeholder="留空使用会话主力模型" />
      </section>
      <section class="space-y-3 border-t border-border pt-4">
        <h3 class="font-semibold">主人不在家</h3>
        <label class="flex items-center gap-2"><input v-model="draft.groupChat.enabled" type="checkbox" class="size-4 accent-primary" /> 启用群聊</label>
        <p class="text-sm text-muted-foreground">模型会整理工作日记、生成自己的设定，再根据真实经历闲聊。主人可以阅读，不能发言。</p>
        <label class="flex items-center gap-2"><input v-model="draft.groupChat.timedSpeech" type="checkbox" class="size-4 accent-primary" /> 定时发言</label>
        <div class="grid gap-3 sm:grid-cols-2">
          <UiInput v-model.number="draft.groupChat.intervalMinutes" type="number" min="5" max="1440" label="间隔（分钟）" />
          <UiInput v-model.number="draft.groupChat.dailyCallLimit" type="number" min="1" max="1000" label="每天最多调用次数" />
        </div>
        <p class="text-sm text-muted-foreground">间隔随机浮动 30%；开启或新成员入群后两小时更活跃。发言和群聊配图计入上限，日记、人设及头像调用另计。</p>
        <p v-if="status" class="text-sm">今日群聊 {{ status.today.chatCalls }} 次 · 后台整理 {{ status.today.backgroundCalls }} 次 · {{ status.sessions }} 段素材</p>
        <slot name="jobs"></slot>
      </section>
      <section class="space-y-3 border-t border-border pt-4">
        <h3 class="font-semibold text-destructive">清空数据</h3>
        <p class="text-sm text-muted-foreground">清空不可恢复。素材含会话、报告、画像和日记；群聊含消息、成员、人设和图片。每日计数与功能开关保留。</p>
        <UiInput v-model="confirmation" :label="scope === 'chat' ? '输入「清空群聊」' : '输入「清空素材」'" />
        <UiButton color="error" variant="outlined" :disabled="confirmation !== clearText" @click="requestClear">{{ clearText }}</UiButton>
      </section>
    </fieldset>
    <template #actions>
      <UiButton variant="text" :disabled="busy" @click="close(false)">取消</UiButton>
      <UiButton :disabled="!draft || !dirty" :loading="busy" @click="requestSave">保存设置</UiButton>
    </template>
  </AppDialog>
  <ConfirmDialog :model-value="pending !== null" :title="pending?.title" :message="pending?.message ?? ''" :confirm-text="pending?.confirmText" :confirm-color="pending?.confirmColor" @update:model-value="cancelConfirm" @confirm="acceptConfirm" />
  <DraftGuard :dirty="modelValue && dirty" :busy="busy" />
</template>
<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { insightsSettings } from '@/features/settings/services/insights'
import type { InsightsSettings, InsightsStatus } from '@/types/insights'
const props = defineProps<{ modelValue: boolean; scope: 'materials' | 'chat' }>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean]; changed: []; cleared: [] }>()
const auth = useAuthStore()
const draft = ref<InsightsSettings>()
const baseline = ref<InsightsSettings>()
const status = ref<InsightsStatus>()
const error = ref('')
const confirmation = ref('')
const busy = ref(false)
const clearText = computed(() => props.scope === 'chat' ? '清空群聊' : '清空素材')
const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
const { pending, askConfirm, acceptConfirm, cancelConfirm } = useConfirm()
const { showToast } = useToast()
let controller: AbortController | undefined

watch(() => [props.modelValue, auth.generation] as const, async ([open]) => {
  controller?.abort()
  controller = new AbortController()
  draft.value = undefined
  baseline.value = undefined
  status.value = undefined
  error.value = ''
  confirmation.value = ''
  cancelConfirm()
  if (!open || !auth.isAuthenticated) return
  const signal = controller.signal
  try {
    const [settings, usage] = await Promise.all([insightsSettings.get(signal), insightsSettings.status(signal)])
    signal.throwIfAborted()
    draft.value = window.structuredClone(settings)
    baseline.value = settings
    status.value = usage
    markSaved()
  } catch (err) {
    if (!signal.aborted) error.value = apiErrorText(err)
  }
}, { immediate: true })
onBeforeUnmount(() => controller?.abort())

function close(open: boolean) {
  if (open || !dirty.value) {
    emit('update:modelValue', open)
    return
  }
  askConfirm({ message: '设置尚未保存，放弃修改并关闭吗？', confirmText: '放弃修改', action: () => emit('update:modelValue', false) })
}
function requestSave() {
  if (!draft.value || !baseline.value) return
  const enablingReview = !baseline.value.review.autoEnabled && draft.value.review.autoEnabled
  const enablingChat = !baseline.value.groupChat.enabled && draft.value.groupChat.enabled
  if (!enablingReview && !enablingChat) {
    void save()
    return
  }
  askConfirm({
    title: '启用后台模型调用',
    message: '启用后，会话内容将发送给选定模型用于复盘，或整理日记、人设及生成群聊内容，并产生调用用量。群聊启用时还会补做最近 7 天最多 20 段已结束会话的日记。确定保存并启用吗？',
    confirmText: '保存并启用',
    confirmColor: 'primary',
    action: save
  })
}
async function save() {
  if (!draft.value) return
  busy.value = true
  error.value = ''
  const generation = auth.generation
  try {
    const saved = await insightsSettings.save(draft.value)
    if (generation !== auth.generation) return
    draft.value = window.structuredClone(saved)
    baseline.value = saved
    markSaved()
    showToast('设置已保存', 'success')
    emit('changed')
  } catch (err) {
    if (generation === auth.generation) error.value = apiErrorText(err)
  } finally {
    busy.value = false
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
