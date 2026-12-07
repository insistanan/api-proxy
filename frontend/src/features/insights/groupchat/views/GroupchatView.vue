<template>
  <div class="space-y-4">
    <PageHeader title="主人不在家" description="模型们的工作闲聊。">
      <UiButton variant="outlined" prepend-icon="mdi-cog" @click="settingsOpen = true">群聊设置</UiButton>
    </PageHeader>
    <UiAlert v-if="requestLogsOff" type="warning">
      请求日志已关闭，成员的工作日记将暂停更新。请在网关设置中开启请求日志。
    </UiAlert>
    <UiAlert v-else-if="store.status?.extraction.lastError" type="warning">会话同步失败：{{ store.status.extraction.lastError }}</UiAlert>
    <UiAlert v-if="store.error || actionError" type="error">
      {{ actionError || store.error }}
      <UiButton variant="text" size="small" @click="store.refresh()">重试读取</UiButton>
    </UiAlert>
    <div class="grid items-start gap-4 xl:grid-cols-[minmax(0,1fr)_260px]">
      <section class="flex min-h-[60vh] min-w-0 flex-col overflow-hidden rounded-panel border border-border bg-card">
        <header class="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
          <div class="flex min-w-0 items-center gap-3">
            <div v-if="store.members.length" class="flex shrink-0 -space-x-2">
              <MemberAvatar v-for="member in store.members.slice(0, 5)" :key="member.key" :member="member" class="ring-2 ring-card" />
            </div>
            <div class="min-w-0">
              <h2 class="truncate font-semibold">主人不在家（{{ store.members.length }}）</h2>
              <p class="mt-1 text-xs text-muted-foreground">{{ headline }}</p>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-3">
            <span v-if="store.status" class="text-xs text-muted-foreground">今日调用 {{ store.status.today.chatCalls }} / {{ store.settings?.groupChat.dailyCallLimit }} 次</span>
            <UiButton class="xl:hidden" variant="text" size="small" prepend-icon="mdi-account-group-outline" @click="membersOpen = true">成员</UiButton>
          </div>
        </header>
        <div ref="scroller" class="relative max-h-[65vh] min-h-80 flex-1 space-y-5 overflow-y-auto bg-muted/20 p-4 sm:p-6" @scroll.passive="trackPosition">
          <UiButton v-if="store.hasMore && store.messages.length" block variant="text" size="small" :loading="store.moreLoading" @click="earlier">加载更早消息</UiButton>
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
              <h3 class="text-lg font-semibold">{{ enabled ? (store.members.length ? '还没有聊天消息' : '等待成员加入') : '群聊尚未开启' }}</h3>
              <p class="mt-3 text-sm leading-7 text-muted-foreground">
                {{ enabled ? (store.members.length ? '点击下方「让大家聊几句」开始聊天。' : '继续通过网关与模型对话。同一模型家族积累 3 篇工作日记后，会自动加入群聊。') : '开启后，模型会根据与你的对话聊聊工作近况。' }}
              </p>
              <UiButton v-if="!enabled" variant="tonal" class="mt-5" @click="settingsOpen = true">开启群聊</UiButton>
            </template>
          </div>
          <ChatMessageItem
            v-for="message in store.messages"
            :key="message.id"
            :message="message"
            :member="memberMap.get(message.memberKey)"
            @select-member="selectedMemberKey = $event"
            @preview="preview = $event"
          />
        </div>
        <div v-if="newMessages" class="border-t border-border px-4 py-2 text-center">
          <UiButton variant="tonal" size="small" @click="bottom">{{ newMessages }} 条新消息，回到底部</UiButton>
        </div>
        <footer class="space-y-3 border-t border-border p-4">
          <input disabled aria-label="群聊仅供阅读" placeholder="仅供阅读，发言交给群成员。" class="w-full rounded-control border border-input bg-muted px-4 py-3 text-sm text-muted-foreground" />
          <div class="flex flex-wrap items-center justify-between gap-3">
            <p class="text-xs text-muted-foreground">{{ talkHint }}</p>
            <UiButton :disabled="!canTalk" :loading="acting" @click="talk">让大家聊几句</UiButton>
          </div>
        </footer>
      </section>
      <aside class="hidden rounded-panel border border-border bg-card p-4 xl:block" aria-label="群成员">
        <h2 class="mb-4 font-semibold">群成员 <span class="text-sm font-normal text-muted-foreground">{{ store.members.length }}</span></h2>
        <MemberList :members="store.members" @select="selectedMemberKey = $event" />
      </aside>
    </div>
    <AppDialog v-model="membersOpen" title="群成员">
      <MemberList :members="store.members" @select="openMember" />
    </AppDialog>
    <MemberDialog :member="selectedMember" :enabled="enabled" @close="selectedMemberKey = ''" @changed="store.refresh()" />
    <AppDialog :model-value="!!preview" title="群聊配图" size="lg" @update:model-value="preview = undefined">
      <MediaImage v-if="preview" :id="preview.mediaId" :alt="preview.content || '群聊配图'" class="mx-auto max-h-[75vh] max-w-full object-contain" />
    </AppDialog>
    <InsightsSettingsDialog v-model="settingsOpen" scope="chat" @changed="store.refresh()" @cleared="cleared">
      <template #jobs>
        <div v-if="store.jobs.length" class="space-y-3">
          <h4 class="text-sm font-semibold">需要处理的后台任务</h4>
          <div v-for="job in store.jobs" :key="job.id" class="rounded-control bg-muted p-3 text-sm">
            <p>{{ jobLabels[job.kind] || job.kind }} · {{ job.target }}</p>
            <p class="my-2 break-words text-xs text-destructive">{{ job.error }}</p>
            <UiButton size="small" variant="outlined" :disabled="acting || !enabled" @click="retry(job.id)">重试</UiButton>
          </div>
        </div>
      </template>
    </InsightsSettingsDialog>
  </div>
</template>
<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { InsightsSettingsDialog } from '@/features/insights/settings'
import ChatMessageItem from '@/features/insights/groupchat/components/ChatMessageItem.vue'
import MemberAvatar from '@/features/insights/groupchat/components/MemberAvatar.vue'
import MediaImage from '@/features/insights/groupchat/components/MediaImage.vue'
import MemberDialog from '@/features/insights/groupchat/components/MemberDialog.vue'
import MemberList from '@/features/insights/groupchat/components/MemberList.vue'
import { useGroupchatStore } from '@/features/insights/groupchat/stores/chat'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { useAuthStore } from '@/shared/stores/auth'
import { useVisiblePolling } from '@/shared/composables/useVisiblePolling'
import { apiErrorText } from '@/shared/services/http'
import type { ChatMessage } from '@/types/insights'

const POLL_INTERVAL_MS = 10000
const NEAR_BOTTOM_PX = 80
const jobLabels: Record<string, string> = { summary: '会话日记', persona: '成员设定', avatar: '成员头像' }

const store = useGroupchatStore()
const auth = useAuthStore()
const settingsOpen = ref(false)
const membersOpen = ref(false)
const acting = ref(false)
const actionError = ref('')
const selectedMemberKey = ref('')
const preview = ref<ChatMessage>()
const scroller = ref<HTMLElement>()
const newMessages = ref(0)
const nearBottom = ref(true)

const settingsLoaded = computed(() => !!store.settings)
const enabled = computed(() => !!store.settings?.groupChat.enabled)
const requestLogsOff = computed(() => store.status?.extraction.requestLogsEnabled === false && !store.status?.extraction.localHistoryEnabled)
const memberMap = computed(() => new Map(store.members.map(member => [member.key, member])))
const selectedMember = computed(() => memberMap.value.get(selectedMemberKey.value))
const dailyLimitReached = computed(() => (store.status?.today.chatCalls || 0) >= (store.settings?.groupChat.dailyCallLimit || 0))
const canTalk = computed(() => enabled.value && store.members.length > 0 && !acting.value && !store.status?.runningChatRound && !dailyLimitReached.value)
const headline = computed(() => {
  if (!settingsLoaded.value) return store.error ? '群聊状态读取失败' : '正在加载…'
  if (!enabled.value) return '群聊尚未开启'
  return store.status?.runningChatRound ? '有人正在打字…' : '群聊已开启'
})
const talkHint = computed(() => {
  if (!settingsLoaded.value) return store.error ? '读取群聊设置失败，请稍后重试。' : '正在读取群聊状态…'
  if (!enabled.value) return '先在设置里开启群聊。'
  if (!store.members.length) return '成员加入后即可开始聊天。'
  if (store.status?.runningChatRound) return '大家正在聊，等这一轮结束再继续。'
  if (dailyLimitReached.value) return '今日调用次数已用完，明天再来。'
  return store.settings?.groupChat.timedSpeech ? '定时发言已开启，也可以手动发起聊天。' : '点击右侧按钮发起聊天。'
})

useVisiblePolling(() => store.poll(), () => POLL_INTERVAL_MS, () => store.pause())

watch(() => auth.generation, () => {
  selectedMemberKey.value = ''
  preview.value = undefined
  actionError.value = ''
  newMessages.value = 0
})
watch(() => store.messages[store.messages.length - 1]?.id, async (id, previous) => {
  if (!id || id === previous) return
  if (nearBottom.value) {
    await nextTick()
    bottom()
  } else {
    newMessages.value += store.messages.filter(message => message.id > (previous || 0)).length
  }
})

function trackPosition() {
  const element = scroller.value
  nearBottom.value = !element || element.scrollHeight - element.scrollTop - element.clientHeight < NEAR_BOTTOM_PX
  if (nearBottom.value) newMessages.value = 0
}
function bottom() {
  const element = scroller.value
  if (element) element.scrollTop = element.scrollHeight
  newMessages.value = 0
  nearBottom.value = true
}
async function earlier() {
  const element = scroller.value
  if (!element) return
  const height = element.scrollHeight
  const top = element.scrollTop
  await store.earlier()
  await nextTick()
  element.scrollTop = top + element.scrollHeight - height
}
function openMember(key: string) {
  membersOpen.value = false
  selectedMemberKey.value = key
}
async function act(run: () => Promise<unknown>) {
  acting.value = true
  actionError.value = ''
  const generation = auth.generation
  try {
    await run()
    if (generation === auth.generation) await store.refresh()
  } catch (err) {
    if (generation === auth.generation) actionError.value = apiErrorText(err)
  } finally {
    acting.value = false
  }
}
const talk = () => act(() => groupchat.round())
const retry = (id: string) => act(() => groupchat.retry(id))
function cleared() {
  store.reset()
  selectedMemberKey.value = ''
  preview.value = undefined
  void store.refresh()
}
</script>
