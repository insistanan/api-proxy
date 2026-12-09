<template>
  <AppDialog :model-value="!!member" :title="member ? (member.nickname || member.displayName) : '成员资料'" :busy="busy" @update:model-value="close">
    <fieldset v-if="member" :disabled="busy" class="space-y-4">
      <div class="flex items-center gap-3">
        <MemberAvatar :member="member" />
        <div>
          <p class="font-medium">{{ member.displayName }} · {{ member.topModel }}</p>
          <p class="text-xs text-muted-foreground">
            {{ member.summaryCount }} 篇日记 · {{ formatDateTimeOr(member.joinedAt) }} 入群 · 最近发言 {{ formatDateTimeOr(member.lastSpokeAt) }}
          </p>
        </div>
      </div>
      <p v-if="member.offlineReason" class="text-sm text-destructive">最近掉线：{{ member.offlineReason }}</p>
      <UiInput v-model="draft.nickname" label="昵称" maxlength="40" />
      <MemberRoutingFields :key="member.key" v-model="draft.routing" :history-model="member.topModel" :disabled="busy" @valid="routingValid = $event" />
      <UiTextarea v-model="draft.persona" label="人设" :rows="12" maxlength="2000" />
      <label class="flex items-center gap-2 text-sm"><input v-model="draft.locked" type="checkbox" class="size-4 accent-primary" /> 锁定人设，保留我的修改</label>
      <p class="text-xs text-muted-foreground">锁定后停止自动更新；取消锁定后，人设会随工作日记更新。</p>
      <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
    </fieldset>
    <template #actions>
      <UiButton variant="outlined" :disabled="busy || !enabled" @click="avatar">生成头像</UiButton>
      <UiButton variant="text" :disabled="busy" @click="close(false)">取消</UiButton>
      <UiButton :disabled="!dirty || !draft.persona.trim() || !routingValid" :loading="busy" @click="save">保存资料</UiButton>
    </template>
  </AppDialog>
  <ConfirmDialog :model-value="pending !== null" :message="pending?.message ?? ''" :confirm-text="pending?.confirmText" @update:model-value="cancelConfirm" @confirm="acceptConfirm" />
  <DraftGuard :dirty="!!member && dirty" :busy="busy" />
</template>
<script setup lang="ts">
import { onBeforeUnmount, reactive, ref, watch } from 'vue'
import type { ChatMember } from '@/types/insights'
import { useAuthStore } from '@/shared/stores/auth'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import MemberAvatar from '@/features/insights/groupchat/components/MemberAvatar.vue'
import MemberRoutingFields from '@/features/insights/groupchat/components/MemberRoutingFields.vue'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { formatDateTimeOr } from '@/shared/utils/datetime'
const props = defineProps<{ member?: ChatMember; enabled: boolean }>()
const emit = defineEmits<{ close: []; changed: [] }>()
const auth = useAuthStore()
const busy = ref(false)
const error = ref('')
const emptyRouting = () => ({ protocol: '', poolId: '', channelId: '', model: '' })
const draft = reactive({ nickname: '', persona: '', locked: false, routing: emptyRouting() })
const routingValid = ref(false)
let saveRequest: AbortController | undefined
onBeforeUnmount(() => saveRequest?.abort())
const { dirty, markSaved } = useDraftSnapshot(() => draft)
const { pending, askConfirm, acceptConfirm, cancelConfirm } = useConfirm()
const { showToast } = useToast()
watch(() => props.member?.key, () => {
  saveRequest?.abort()
  Object.assign(draft, { nickname: props.member?.nickname || '', persona: props.member?.persona || '', locked: props.member?.personaLocked || false, routing: { ...emptyRouting(), ...props.member?.routing } })
  error.value = ''
  markSaved()
}, { immediate: true })
watch(() => auth.generation, () => {
  saveRequest?.abort()
  Object.assign(draft, { nickname: '', persona: '', locked: false, routing: emptyRouting() })
  markSaved()
  error.value = ''
  cancelConfirm()
  emit('close')
})
function close(open: boolean) {
  if (open) return
  if (!dirty.value) emit('close')
  else askConfirm({ message: '资料尚未保存，放弃修改并关闭吗？', confirmText: '放弃修改', action: () => emit('close') })
}
async function run(action: () => Promise<void>) {
  const generation = auth.generation
  busy.value = true
  error.value = ''
  try {
    await action()
    if (generation === auth.generation) emit('changed')
  } catch (err) {
    if (generation === auth.generation) error.value = apiErrorText(err)
  } finally {
    busy.value = false
  }
}
function save() {
  const key = props.member?.key
  if (!key) return
  if (!routingValid.value) return
  const request = new AbortController()
  saveRequest = request
  const generation = auth.generation
  return run(async () => {
    await groupchat.edit(key, { ...draft, routing: { ...draft.routing } }, request.signal)
    if (request.signal.aborted || generation !== auth.generation || props.member?.key !== key) return
    markSaved()
    showToast('成员资料已保存', 'success')
  })
}
function avatar() {
  const key = props.member?.key
  if (!key) return
  askConfirm({
    message: '将根据当前已保存的人设调用模型生成头像，产生文本与生图用量。继续吗？',
    confirmText: '生成头像',
    action: () => run(async () => {
      await groupchat.avatar(key)
      showToast('头像任务已排队', 'success')
    })
  })
}
</script>
