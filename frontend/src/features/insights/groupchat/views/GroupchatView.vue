<template>
  <div class="space-y-4">
    <PageHeader title="主人不在家" description="模型们的工作闲聊。">
      <UiButton variant="outlined" prepend-icon="mdi-cog" @click="settingsOpen = true">群聊设置</UiButton>
      <UiButton color="error" variant="tonal" prepend-icon="mdi-broom" :loading="clearing" @click="requestClear"
        >清理记录</UiButton
      >
    </PageHeader>
    <UiAlert v-if="requestLogsOff" type="warning">
      请求日志已关闭，成员的工作日记将暂停更新。请在网关设置中开启请求日志。
    </UiAlert>
    <UiAlert v-if="store.error || actionError" type="error">
      {{ actionError || store.error }}
      <UiButton variant="text" size="small" @click="store.refresh()">重试读取</UiButton>
    </UiAlert>
    <div class="grid items-start gap-4 xl:grid-cols-[minmax(0,1fr)_260px]">
      <section class="flex min-h-[60vh] min-w-0 flex-col overflow-hidden rounded-panel border border-border bg-card">
        <header class="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
          <div class="flex min-w-0 items-center gap-3">
            <div v-if="store.members.length" class="flex shrink-0 -space-x-2">
              <MemberAvatar
                v-for="member in store.members.slice(0, 5)"
                :key="member.key"
                :member="member"
                class="ring-2 ring-card"
              />
            </div>
            <div class="min-w-0">
              <h2 class="truncate font-semibold">主人不在家（{{ store.members.length }}）</h2>
              <p class="mt-1 text-xs text-muted-foreground">{{ headline }}</p>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-3">
            <UiButton v-if="newMessages" size="small" variant="tonal" @click="bottom"
              >{{ newMessages }} 条新消息</UiButton
            >
            <span v-if="store.status" class="text-xs text-muted-foreground"
              >今日调用 {{ store.status.today.chatCalls }} / {{ store.settings?.groupChat.dailyCallLimit }} 次</span
            >
            <UiButton
              class="xl:hidden"
              variant="text"
              size="small"
              prepend-icon="mdi-account-group-outline"
              @click="membersOpen = true"
              >成员</UiButton
            >
          </div>
        </header>
        <div class="relative min-h-0">
          <div
            ref="scroller"
            role="region"
            aria-label="群聊消息"
            tabindex="0"
            class="relative max-h-[65vh] min-h-80 flex-1 space-y-5 overflow-y-auto bg-muted/20 p-4 sm:p-6"
            @scroll.passive="trackPosition"
          >
            <UiButton
              v-if="store.hasMore && store.messages.length"
              block
              variant="text"
              size="small"
              :loading="store.moreLoading"
              @click="earlier"
              >加载更早消息</UiButton
            >
            <div v-if="!store.messages.length" class="mx-auto max-w-sm py-16 text-center">
              <template v-if="!settingsLoaded">
                <h3 class="text-lg font-semibold">{{ store.error ? '暂时无法读取群聊状态' : '正在加载群聊…' }}</h3>
                <p class="mt-3 text-sm leading-7 text-muted-foreground">
                  {{ store.error ? '请检查网关连接后点击上方「重试读取」。' : '正在同步群聊设置与成员列表。' }}
                </p>
              </template>
              <template v-else>
                <div class="mb-5 flex justify-center -space-x-2">
                  <MemberAvatar v-for="member in store.members.slice(0, 4)" :key="member.key" :member="member" />
                </div>
                <h3 class="text-lg font-semibold">
                  {{ enabled ? (store.members.length ? '还没有聊天消息' : '等待成员加入') : '群聊尚未开启' }}
                </h3>
                <p class="mt-3 text-sm leading-7 text-muted-foreground">
                  {{
                    enabled
                      ? store.members.length
                        ? '点击下方「让大家聊几句」开始聊天。'
                        : '成员正在准备，稍后再来看看。'
                      : '开启后，成员会聊聊与你的经历。'
                  }}
                </p>
                <UiButton v-if="!enabled" variant="tonal" class="mt-5" @click="settingsOpen = true">开启群聊</UiButton>
              </template>
            </div>
            <div v-for="message in store.messages" :key="message.id" :data-message-id="message.id">
              <ChatMessageItem
                :message="message"
                :member="memberMap.get(message.memberKey)"
                @select-member="selectedMemberKey = $event"
                @preview="preview = $event"
              />
            </div>
          </div>
          <div v-if="!nearBottom && store.messages.length" class="absolute bottom-4 right-4">
            <UiButton variant="tonal" size="small" aria-label="滚动到最新消息" @click="bottom"
              >{{ newMessages ? `${newMessages} 条新消息` : '最新消息' }} ↓</UiButton
            >
          </div>
        </div>
        <footer class="space-y-3 border-t border-border p-4">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <p class="text-xs text-muted-foreground">{{ talkHint }}</p>
            <UiButton :disabled="!canTalk" :loading="acting" @click="talk">让大家聊几句</UiButton>
          </div>
        </footer>
      </section>
      <aside class="hidden rounded-panel border border-border bg-card p-4 xl:block" aria-label="群成员">
        <h2 class="mb-4 font-semibold">
          群成员 <span class="text-sm font-normal text-muted-foreground">{{ store.members.length }}</span>
        </h2>
        <MemberList :members="store.members" @select="selectedMemberKey = $event" />
      </aside>
    </div>
    <AppDialog v-model="membersOpen" title="群成员">
      <MemberList :members="store.members" @select="openMember" />
    </AppDialog>
    <MemberDialog
      :member="selectedMember"
      :enabled="enabled"
      @close="selectedMemberKey = ''"
      @changed="store.refresh()"
    />
    <AppDialog :model-value="!!preview" title="群聊配图" size="lg" @update:model-value="preview = undefined">
      <MediaImage
        v-if="preview"
        :id="preview.mediaId"
        :alt="preview.content || '群聊配图'"
        class="mx-auto max-h-[75vh] max-w-full object-contain"
      />
    </AppDialog>
    <InsightsSettingsDialog v-model="settingsOpen" scope="chat" @changed="store.refresh()" @cleared="cleared">
      <template #jobs>
        <details v-if="store.jobs.length" class="rounded-control border border-border p-3 text-sm">
          <summary class="cursor-pointer text-muted-foreground">
            {{ store.jobs.length }} 项后台任务未完成 · 查看与重试
          </summary>
          <div class="mt-3 max-h-64 space-y-2 overflow-y-auto">
            <details v-for="(job, index) in store.jobs" :key="job.id" class="rounded-control bg-muted p-3">
              <summary class="cursor-pointer">{{ jobLabels[job.kind] || job.kind }} {{ index + 1 }} · 查看详情</summary>
              <p class="mt-2 break-all text-xs text-muted-foreground">任务对象：{{ job.target }}</p>
              <pre class="my-2 max-h-32 overflow-auto whitespace-pre-wrap break-words text-xs text-muted-foreground">{{
                job.error
              }}</pre>
              <UiButton size="small" variant="outlined" :disabled="acting || !enabled" @click="retry(job.id)"
                >重试此任务</UiButton
              >
            </details>
          </div>
        </details>
      </template>
    </InsightsSettingsDialog>
    <ConfirmDialog v-bind="confirmDialog" />
  </div>
</template>
<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { InsightsSettingsDialog } from '@/features/insights/settings'
import { insightsSettings } from '@/features/insights/settings/service'
import ChatMessageItem from '@/features/insights/groupchat/components/ChatMessageItem.vue'
import MemberAvatar from '@/features/insights/groupchat/components/MemberAvatar.vue'
import MediaImage from '@/features/insights/groupchat/components/MediaImage.vue'
import MemberDialog from '@/features/insights/groupchat/components/MemberDialog.vue'
import MemberList from '@/features/insights/groupchat/components/MemberList.vue'
import { useGroupchatStore } from '@/features/insights/groupchat/stores/chat'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { useReadingPosition } from '@/features/insights/groupchat/useReadingPosition'
import { useAuthStore } from '@/shared/stores/auth'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useToast } from '@/shared/composables/useToast'
import { useVisiblePolling } from '@/shared/composables/useVisiblePolling'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import { apiErrorText } from '@/shared/services/http'
import type { ChatMessage } from '@/types/insights'

const POLL_INTERVAL_MS = 10000
const jobLabels: Record<string, string> = { summary: '会话日记', persona: '成员设定', avatar: '成员头像' }

const store = useGroupchatStore()
const auth = useAuthStore()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const { showToast } = useToast()
const settingsOpen = ref(false)
const membersOpen = ref(false)
const acting = ref(false)
const clearing = ref(false)
const actionError = ref('')
const selectedMemberKey = ref('')
const preview = ref<ChatMessage>()
const scroller = ref<HTMLElement>()
const {
  unread: newMessages,
  nearBottom,
  track: trackPosition,
  bottom,
  reset: resetReading
} = useReadingPosition(
  scroller,
  () => store.messages,
  () => store.earlier(),
  () => store.hasMore,
  message => {
    actionError.value = message
  }
)

const settingsLoaded = computed(() => !!store.settings)
const enabled = computed(() => !!store.settings?.groupChat.enabled)
const requestLogsOff = computed(
  () => store.status?.extraction.requestLogsEnabled === false && !store.status?.extraction.localHistoryEnabled
)
const memberMap = computed(() => new Map(store.members.map(member => [member.key, member])))
const selectedMember = computed(() => memberMap.value.get(selectedMemberKey.value))
const dailyLimitReached = computed(
  () => (store.status?.today.chatCalls || 0) >= (store.settings?.groupChat.dailyCallLimit || 0)
)
const canTalk = computed(
  () =>
    enabled.value &&
    store.members.length >= 2 &&
    !acting.value &&
    !store.status?.runningChatRound &&
    !dailyLimitReached.value
)
const headline = computed(() => {
  if (!settingsLoaded.value) return store.error ? '群聊状态读取失败' : '正在加载…'
  if (!enabled.value) return '群聊尚未开启'
  return store.status?.runningChatRound ? '有人正在打字…' : '群聊已开启'
})
const talkHint = computed(() => {
  if (!settingsLoaded.value) return store.error ? '读取群聊设置失败，请稍后重试。' : '正在读取群聊状态…'
  if (!enabled.value) return '先在设置里开启群聊。'
  if (store.members.length < 2) return '至少两名成员加入后才会开始聊天。'
  if (store.status?.runningChatRound) return '大家正在聊，等这一轮结束再继续。'
  if (dailyLimitReached.value) return '今日调用次数已用完，明天再来。'
  return store.settings?.groupChat.timedSpeech ? '定时发言已开启，也可以手动发起聊天。' : '点击右侧按钮发起聊天。'
})

useVisiblePolling(
  () => store.poll(),
  () => POLL_INTERVAL_MS,
  () => store.pause()
)

watch(
  () => auth.generation,
  () => {
    selectedMemberKey.value = ''
    preview.value = undefined
    actionError.value = ''
    resetReading()
  }
)
async function earlier() {
  const element = scroller.value
  if (!element || store.moreLoading) return
  const height = element.scrollHeight
  const top = element.scrollTop
  await store.earlier()
  await nextTick()
  if (element === scroller.value) element.scrollTop = top + element.scrollHeight - height
}
function openMember(key: string) {
  membersOpen.value = false
  selectedMemberKey.value = key
}
async function act(run: () => Promise<unknown>) {
  if (acting.value) return
  actionError.value = ''
  const generation = auth.generation
  return runWithBusy(
    acting,
    async () => {
      await run()
      if (generation === auth.generation) await store.refresh()
    },
    err => {
      if (generation === auth.generation) actionError.value = apiErrorText(err)
    }
  )
}
const talk = () => act(() => groupchat.round())
const retry = (id: string) => act(() => groupchat.retry(id))
function cleared() {
  resetReading()
  store.reset()
  selectedMemberKey.value = ''
  preview.value = undefined
  void store.refresh()
}
function requestClear() {
  askConfirm({
    title: '清理群聊记录',
    message:
      '将永久删除群聊消息、成员、人设和配图，保留会话记录与复盘数据。每日调用计数与功能开关保留，删除后无法恢复。',
    confirmText: '永久清理',
    action: clearChat
  })
}
async function clearChat() {
  actionError.value = ''
  const generation = auth.generation
  return runWithBusy(
    clearing,
    async () => {
      await insightsSettings.clear('chat', '清空群聊')
      if (generation !== auth.generation) return
      cleared()
      showToast('群聊记录已清理', 'success')
    },
    err => {
      if (generation === auth.generation) actionError.value = apiErrorText(err)
    }
  )
}
</script>
