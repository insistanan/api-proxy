<template>
  <section aria-label="森林时钟">
    <p class="text-sm leading-6 text-muted-foreground">记录专注和休息时间，也可设置查看 Agent 任务进度的提醒。</p>
    <p class="mt-2 text-xs leading-5 text-muted-foreground">
      累计专注 50 分钟获得一棵月光林树木；累计完成并确认休息 10 分钟获得一棵休憩林树木。等待 Agent 的时间单独记录。
    </p>
    <AutoBreakBanner class="mt-3" :disabled="busy" @busy="reminderBusy = $event" />
    <p v-if="syncError" role="status" class="mt-2 text-xs text-destructive">{{ syncError }}</p>
    <div v-if="timer" class="mt-3 space-y-3">
      <div class="flex flex-wrap items-baseline justify-between gap-2">
        <span class="text-sm text-muted-foreground">{{ state }}</span>
        <strong v-if="timer.mode && timer.mode !== 'focus-due'" class="font-mono text-2xl tabular-nums">{{
          clock(remaining)
        }}</strong>
      </div>
      <div v-if="timer.waitStarted" class="rounded-control bg-muted px-3 py-2 text-sm">
        <p>已等待 Agent {{ clock(now - timer.waitStarted) }}</p>
        <p v-if="timer.waitDue" class="text-xs text-muted-foreground">
          {{ timer.waitDue <= now ? '已到回看时间' : `距回看还有 ${clock(timer.waitDue - now)}` }}
        </p>
        <UiButton class="mt-1" variant="text" size="small" :disabled="busy" @click="send('end-wait')"
          >我回来了</UiButton
        >
      </div>
      <div v-if="timer.mode !== 'rest'" class="flex flex-wrap gap-2">
        <UiButton v-if="timer.mode === 'paused'" color="primary" size="small" :disabled="busy" @click="send('resume')"
          >继续专注</UiButton
        >
        <UiButton
          v-else-if="timer.mode !== 'focus' || expired"
          color="primary"
          size="small"
          :disabled="busy"
          @click="send('focus', focusMinutes)"
          >专注 {{ focusMinutes }} 分钟</UiButton
        >
        <UiButton
          v-if="timer.mode === 'focus' && !expired"
          variant="outlined"
          size="small"
          :disabled="busy"
          @click="send('pause')"
          >暂停</UiButton
        >
        <UiButton variant="outlined" size="small" :disabled="busy" @click="send('rest', restMinutes)"
          >休息 {{ restMinutes }} 分钟</UiButton
        >
      </div>
      <div class="flex flex-wrap gap-2">
        <UiButton
          v-if="!timer.waitStarted"
          variant="text"
          size="small"
          :disabled="busy"
          @click="send('handoff', reviewMinutes)"
          >开始等待计时</UiButton
        >
        <UiButton
          v-if="timer.mode === 'rest' && expired"
          color="primary"
          size="small"
          :disabled="busy"
          @click="send('confirm-rest')"
          >确认完成休息</UiButton
        >
        <UiButton v-if="timer.mode" variant="text" size="small" :disabled="busy" @click="send('end')">{{
          timer.mode === 'rest' ? '取消休息' : '结束专注'
        }}</UiButton>
      </div>
      <details class="text-sm">
        <summary class="cursor-pointer text-muted-foreground">时长与提醒</summary>
        <div class="mt-2 flex gap-2">
          <UiButton variant="outlined" size="small" @click="preset(25, 5)">25 / 5</UiButton>
          <UiButton variant="outlined" size="small" @click="preset(50, 10)">50 / 10</UiButton>
        </div>
        <div class="mt-2 grid gap-2 sm:grid-cols-3">
          <label class="text-xs"
            >专注（分钟）<input
              v-model.number="focusMinutes"
              type="number"
              class="field-surface mt-1 w-full p-1.5"
              min="1"
              max="240"
          /></label>
          <label class="text-xs"
            >休息（分钟）<input
              v-model.number="restMinutes"
              type="number"
              class="field-surface mt-1 w-full p-1.5"
              min="1"
              max="240"
          /></label>
          <label class="text-xs"
            >查看提醒（分钟）<input
              v-model.number="reviewMinutes"
              type="number"
              class="field-surface mt-1 w-full p-1.5"
              min="0"
              max="240"
          /></label>
        </div>
        <p class="mt-1 text-xs text-muted-foreground">
          等待计时只记录时间并提醒查看进度，需要先在客户端交给 Agent 执行任务。查看提醒设为 0 时不提醒。
        </p>
        <label class="mt-3 flex items-center gap-2"
          ><input
            type="checkbox"
            :checked="timer.auto.enabled"
            :disabled="busy"
            @change="setAuto(($event.target as HTMLInputElement).checked)"
          />自动休息提醒</label
        >
        <p class="mt-1 text-xs leading-5 text-muted-foreground">
          根据网关使用情况，在连续活动 50 分钟后提醒休息。手动计时期间暂停自动提醒。
        </p>
        <label class="mt-3 flex items-center gap-2"
          ><input
            type="checkbox"
            :checked="preferences.value.desktop"
            @change="enableDesktop(($event.target as HTMLInputElement).checked)"
          />计时与休息提醒同时发桌面通知</label
        >
        <p v-if="desktop" class="text-xs text-muted-foreground">{{ desktop }}</p>
      </details>
      <p v-if="error" class="text-sm text-destructive" role="alert">{{ error }}</p>
      <p v-if="preferenceError" class="text-xs text-destructive" role="status">{{ preferenceError }}</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { errorMessage } from '@/shared/utils/errors'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import UiButton from '@/shared/ui/button/Button.vue'
import { formatTimerActionError, useForest } from '@/features/usage-journal/forest/store'
import { useTimerPreferences } from '@/features/usage-journal/forest/timer-preferences'
import AutoBreakBanner from '@/features/usage-journal/forest/AutoBreakBanner.vue'

const forest = useForest()
const { timer, receivedAt, syncError } = storeToRefs(forest)
const emit = defineEmits<{ changed: [] }>()
const tick = ref(Date.now())
const sending = ref(false),
  reminderBusy = ref(false)
const busy = computed(() => sending.value || reminderBusy.value)
const error = ref('')
const preferences = useTimerPreferences()
const preferenceError = computed(() => preferences.error)
const desktop = ref('')
const focusMinutes = computed({ get: () => preferences.value.focus, set: focus => preferences.update({ focus }) })
const restMinutes = computed({ get: () => preferences.value.rest, set: rest => preferences.update({ rest }) })
const reviewMinutes = computed({ get: () => preferences.value.review, set: review => preferences.update({ review }) })
let interval: number
const now = computed(() =>
  timer.value ? timer.value.serverNow + Math.max(0, tick.value - receivedAt.value) : tick.value
)
const remaining = computed(() =>
  timer.value?.mode === 'paused' ? timer.value.left : Math.max(0, (timer.value?.due ?? 0) - now.value)
)
const expired = computed(() => remaining.value === 0)
const state = computed(() => {
  switch (timer.value?.mode) {
    case 'focus':
      return expired.value ? '本轮专注到期' : '专注中'
    case 'focus-due':
      return '本轮专注已完成'
    case 'paused':
      return '专注已暂停'
    case 'rest':
      return expired.value ? '等待确认休息' : '休息中'
    default:
      return '当前未计时'
  }
})

function clock(ms: number) {
  const seconds = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(seconds / 60)
    .toString()
    .padStart(2, '0')}:${(seconds % 60).toString().padStart(2, '0')}`
}
function preset(focus: number, rest: number) {
  focusMinutes.value = focus
  restMinutes.value = rest
}

async function send(action: string, minutes = 0) {
  if (busy.value) return
  sending.value = true
  error.value = ''
  try {
    if (!Number.isInteger(minutes) || minutes < (action === 'focus' || action === 'rest' ? 1 : 0) || minutes > 240)
      throw new Error('请输入有效的计时分钟数')
    await forest.command(action, minutes)
    emit('changed')
  } catch (cause) {
    error.value = await formatTimerActionError(cause, () => forest.refreshTimer())
  } finally {
    tick.value = Date.now()
    sending.value = false
  }
}
async function enableDesktop(enabled: boolean) {
  desktop.value = ''
  if (enabled) {
    try {
      if (!window.isSecureContext || typeof Notification === 'undefined')
        throw new Error('当前浏览器环境不支持桌面通知')
      const permission =
        Notification.permission === 'default' ? await Notification.requestPermission() : Notification.permission
      if (permission !== 'granted') throw new Error('请在浏览器站点设置中允许通知')
    } catch (cause) {
      desktop.value = errorMessage(cause)
      return
    }
  }
  preferences.update({ desktop: enabled })
}
async function setAuto(enabled: boolean) {
  if (busy.value) return
  sending.value = true
  error.value = ''
  try {
    await forest.autoBreak(enabled ? 'enable' : 'disable')
  } catch (cause) {
    error.value = await formatTimerActionError(cause, () => forest.refreshTimer())
  } finally {
    sending.value = false
  }
}
onMounted(() => {
  interval = window.setInterval(() => {
    tick.value = Date.now()
  }, 500)
})
onUnmounted(() => window.clearInterval(interval))
</script>
