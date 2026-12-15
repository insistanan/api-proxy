<template>
  <teleport to="body">
    <transition-group name="gate-notif" tag="div" class="gate-notif-stack" aria-live="assertive">
      <div
        v-if="pollError || decisionError || notifications.desktopError"
        key="gate-error"
        class="gate-notif"
        role="status"
      >
        {{ decisionError || pollError || notifications.desktopError }}
        <UiButton v-if="decisionError" size="small" variant="text" @click="decisionError = ''">关闭提示</UiButton>
      </div>
      <div
        v-for="item in pendingItems"
        :key="item.id"
        class="gate-notif"
        :class="item.aiVerdict === 'allow' ? 'gate-notif--allow' : 'gate-notif--block'"
        role="alert"
      >
        <div class="gate-notif__head">
          <UiIcon size="18" :color="item.aiVerdict === 'allow' ? 'warning' : 'error'">
            {{ item.aiVerdict === 'allow' ? 'mdi-shield-check' : 'mdi-shield-alert' }}
          </UiIcon>
          <span class="gate-notif__title">
            {{ item.aiVerdict === 'allow' ? 'AI 已放行命令' : '危险命令待确认' }}
          </span>
          <span class="gate-notif__meta">{{ item.apiType }} · {{ item.rule }}</span>
        </div>
        <pre class="gate-notif__command">{{ item.command }}</pre>
        <details v-if="item.executionContext">
          <summary>执行参数{{ item.toolName ? ` · ${item.toolName}` : '' }}</summary>
          <pre class="gate-notif__command">{{ item.executionContext }}</pre>
        </details>
        <div class="gate-notif__reason">决定仅适用于本会话中相同命令、工具及执行参数。已交付的内容无法撤回。</div>
        <div v-if="item.aiReason" class="gate-notif__reason">AI：{{ item.aiReason }}</div>
        <p v-if="verifyingId === item.id" role="status">正在核对处理结果</p>
        <p v-else-if="!canDecide(item, now)" role="status">审批已到期，请查看审批历史</p>
        <div v-else class="gate-notif__actions">
          <template v-if="item.aiVerdict === 'block'">
            <UiButton
              size="small"
              variant="flat"
              color="success"
              :loading="decidingId === item.id"
              :disabled="decidingId !== null || verifyingId !== null"
              @click="decide(item, 'allow')"
            >
              放行本命令
            </UiButton>
            <UiButton
              size="small"
              variant="tonal"
              color="error"
              :loading="decidingId === item.id"
              :disabled="decidingId !== null || verifyingId !== null"
              @click="decide(item, 'block')"
            >
              拦截
            </UiButton>
          </template>
          <template v-else>
            <UiButton
              size="small"
              variant="flat"
              color="error"
              :loading="decidingId === item.id"
              :disabled="decidingId !== null || verifyingId !== null"
              @click="decide(item, 'block')"
            >
              阻止后续同命令
            </UiButton>
          </template>
        </div>
        <UiProgress
          :model-value="progressOf(item)"
          :color="item.aiVerdict === 'allow' ? 'warning' : 'error'"
          height="3"
          rounded
          class="gate-notif__progress"
        />
      </div>
    </transition-group>
  </teleport>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GatePending } from '@/types'
import { isPendingActionAvailable } from '@/features/observability/utils/pendingAction'
import { securityGateApi } from '@/api/security'
import { useAuthStore } from '@/shared/stores/auth'
import { useNotificationStore } from '@/shared/stores/notifications'

// 危险命令 AI 闸门的全局通知：仅在闸门启用时轮询待确认列表，新命中时声音 + 气泡 + 浏览器系统通知。
// 每次只保留一个在途轮询；内容安全关闭或页面切到后台时停止轮询。

const POLL_ACTIVE_MS = 500
// 空闲轮询间隔：闸门开启时仍需尽快发现新命令，但 2s 对后台常驻页面偏密；
// 5s 在 4s 请求超时之上仍留足余量，有待确认项时回落到 POLL_ACTIVE_MS。
const POLL_IDLE_MS = 5000
const GATE_CONFIG_EVENT = 'gate-config-changed'
// 已知 pending 的 ID 集合，用于识别"新出现"的条目（触发声音/系统通知）。
const knownIds = new Set<number>()

const authStore = useAuthStore()
const notifications = useNotificationStore()
const pendingItems = ref<GatePending[]>([])
const decidingId = ref<number | null>(null)
const verifyingId = ref<number | null>(null)
const now = ref(Date.now())
const pollError = ref('')
const decisionError = ref('')
let stopped = false
let pollInFlight = false
let pendingRevision = 0
let pollController: AbortController | null = null
let decisionController: AbortController | null = null
// null 表示尚未探测服务端开关状态，false 表示内容安全/AI 闸门已关闭。
let gateEnabled: boolean | null = null

let pollTimer: ReturnType<typeof setTimeout> | null = null
let progressTimer: ReturnType<typeof setInterval> | null = null

const isAuthenticated = computed(() => authStore.isAuthenticated)

const syncProgressTimer = () => {
  const shouldRun = !stopped && pendingItems.value.length > 0 && !document.hidden
  if (shouldRun && progressTimer === null) {
    now.value = Date.now()
    progressTimer = setInterval(refreshClock, 200)
  } else if (!shouldRun && progressTimer !== null) {
    clearInterval(progressTimer)
    progressTimer = null
  }
}

const clearPollTimer = () => {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

const clearPendingState = () => {
  pendingItems.value = []
  verifyingId.value = null
  knownIds.clear()
  pollError.value = ''
  syncProgressTimer()
}

const stopPollingAndClear = () => {
  pendingRevision++
  clearPollTimer()
  pollController?.abort()
  clearPendingState()
}

const poll = async () => {
  if (stopped || pollInFlight) return
  if (!isAuthenticated.value || document.hidden || gateEnabled === false) {
    if (!isAuthenticated.value) {
      gateEnabled = null
      clearPendingState()
    }
    return
  }
  pollInFlight = true
  const revision = pendingRevision
  const controller = new AbortController()
  pollController = controller
  const timeout = setTimeout(() => controller.abort(), 4000)
  let shouldReschedule = true
  try {
    const response = await securityGateApi.getGatePending(controller.signal)
    if (stopped || revision !== pendingRevision || decidingId.value !== null) return
    if (!Array.isArray(response.pending)) throw new Error('命令审核通知返回格式无效')
    const fresh = response.pending
    const verifying = verifyingId.value
    if (verifying !== null) {
      const item = fresh.find(row => row.id === verifying)
      decisionError.value =
        item && isPendingActionAvailable(item, Date.now(), null)
          ? '命令仍待处理，请核对后再决定'
          : '此命令已不在有效待办中，请查看审批历史'
      verifyingId.value = null
    }
    if (pendingItems.value.some(previous => !fresh.some(item => item.id === previous.id))) {
      window.dispatchEvent(new Event('gate-decided'))
    }
    if (typeof response.enabled === 'boolean') {
      gateEnabled = response.enabled
    }
    if (gateEnabled === false && fresh.length === 0) {
      clearPendingState()
      shouldReschedule = false
      return
    }
    const arrivals = fresh.filter(item => !knownIds.has(item.id))
    for (const item of arrivals) {
      notifications.addMessage(
        `${item.aiVerdict === 'allow' ? 'AI 已放行命令，已交付内容无法撤回' : '危险命令待确认'}，请查看待办详情`,
        item.aiVerdict === 'allow' ? 'warning' : 'error',
        { level: 'warning', source: '命令审核', key: `gate:${item.id}` }
      )
    }
    knownIds.clear()
    for (const item of fresh) knownIds.add(item.id)
    if (arrivals.length > 0) {
      playAlertSound()
    }
    pendingItems.value = fresh
    pollError.value = ''
    syncProgressTimer()
  } catch (err) {
    if (!stopped && revision === pendingRevision) {
      pollError.value = controller.signal.aborted
        ? '命令审核通知读取超时，正在重试'
        : err instanceof Error
          ? err.message
          : '命令审核通知读取失败'
    }
  } finally {
    clearTimeout(timeout)
    pollInFlight = false
    if (pollController === controller) pollController = null
    if (shouldReschedule && !stopped && isAuthenticated.value && !document.hidden && gateEnabled !== false) {
      schedule(revision !== pendingRevision ? 0 : pendingItems.value.length > 0 ? POLL_ACTIVE_MS : POLL_IDLE_MS)
    }
  }
}

const schedule = (delay: number) => {
  if (stopped) return
  clearPollTimer()
  pollTimer = setTimeout(poll, delay)
}

function canDecide(item: GatePending, time: number) {
  return isPendingActionAvailable(item, time, verifyingId.value)
}

const decide = async (item: GatePending, decision: 'allow' | 'block') => {
  if (decidingId.value !== null || verifyingId.value !== null || !canDecide(item, Date.now()) || !knownIds.has(item.id))
    return
  decidingId.value = item.id
  decisionError.value = ''
  pendingRevision++
  const controller = new AbortController()
  decisionController = controller
  const timeout = setTimeout(() => controller.abort(), 4000)
  try {
    await securityGateApi.decideGatePending(item.id, decision, controller.signal)
    if (stopped) return
    const outcome =
      decision === 'allow' ? '已放行' : item.aiVerdict === 'allow' ? '已禁止后续同命令，已交付内容无法撤回' : '已拦截'
    notifications.addMessage(`命令审核 · ${outcome}`, 'success', {
      level: 'notice',
      source: '命令审核',
      key: `gate-decision:${item.id}:${decision}`
    })
    pendingItems.value = pendingItems.value.filter(pending => pending.id !== item.id)
    knownIds.delete(item.id)
    window.dispatchEvent(new Event('gate-decided'))
    syncProgressTimer()
  } catch (err) {
    if (!stopped) {
      verifyingId.value = item.id
      decisionError.value = controller.signal.aborted
        ? '命令决定提交超时，正在刷新确认状态'
        : err instanceof Error
          ? err.message
          : '提交命令决定失败，请重试'
    }
  } finally {
    clearTimeout(timeout)
    if (decisionController === controller) decisionController = null
    pendingRevision++
    decidingId.value = null
    schedule(0)
  }
}

const progressOf = (item: GatePending): number => {
  const expires = new Date(item.expiresAt).getTime()
  // 后端不暴露窗口起点时长，用 createdAt 与 expiresAt 反推总时长。
  const created = new Date(item.createdAt).getTime()
  const total = Math.max(expires - created, 1)
  const remain = expires - now.value
  return Math.max(0, Math.min(100, (remain / total) * 100))
}

// ----- 声音（Web Audio 合成三连音，无音频文件依赖）-----
let audioCtx: AudioContext | null = null

const playAlertSound = () => {
  try {
    if (!audioCtx) audioCtx = new AudioContext()
    if (audioCtx.state === 'suspended') {
      void audioCtx.resume()
    }
    const start = audioCtx.currentTime
    // 三连下行短音，警示感强且不刺耳。
    const tones = [880, 660, 880]
    tones.forEach((frequency, index) => {
      const oscillator = audioCtx!.createOscillator()
      const gain = audioCtx!.createGain()
      oscillator.type = 'sine'
      oscillator.frequency.value = frequency
      const toneStart = start + index * 0.18
      gain.gain.setValueAtTime(0.0001, toneStart)
      gain.gain.exponentialRampToValueAtTime(0.12, toneStart + 0.02)
      gain.gain.exponentialRampToValueAtTime(0.0001, toneStart + 0.16)
      oscillator.connect(gain).connect(audioCtx!.destination)
      oscillator.onended = () => {
        oscillator.disconnect()
        gain.disconnect()
      }
      oscillator.start(toneStart)
      oscillator.stop(toneStart + 0.18)
    })
  } catch {
    // 浏览器限制自动播放等场景静默跳过：气泡本身已是可见提醒。
  }
}

const refreshClock = () => {
  now.value = Date.now()
}

const handleVisibilityChange = () => {
  syncProgressTimer()
  if (document.hidden) {
    clearPollTimer()
    return
  }
  if (isAuthenticated.value && gateEnabled !== false) {
    schedule(0)
  }
}

const handleGateConfigChanged = (event: Event) => {
  const detail = (event as CustomEvent<{ enabled?: boolean }>).detail
  if (detail?.enabled === false) {
    gateEnabled = false
    stopPollingAndClear()
    return
  }
  gateEnabled = null
  if (isAuthenticated.value && !document.hidden) {
    schedule(0)
  }
}

watch(isAuthenticated, authed => {
  gateEnabled = null
  if (!authed) {
    stopPollingAndClear()
    return
  }
  if (!document.hidden) {
    schedule(0)
  }
})

onMounted(() => {
  document.addEventListener('visibilitychange', handleVisibilityChange)
  window.addEventListener(GATE_CONFIG_EVENT, handleGateConfigChanged)
  if (isAuthenticated.value && !document.hidden) {
    schedule(0)
  }
})

onBeforeUnmount(() => {
  stopped = true
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  window.removeEventListener(GATE_CONFIG_EVENT, handleGateConfigChanged)
  pollController?.abort()
  decisionController?.abort()
  knownIds.clear()
  clearPollTimer()
  if (progressTimer !== null) clearInterval(progressTimer)
  if (audioCtx) {
    void audioCtx.close().catch(() => undefined)
    audioCtx = null
  }
})
</script>

<style scoped>
@reference "@/styles/index.css";

.gate-notif-stack {
  @apply fixed [top:calc(var(--app-header-height,_56px)_+_12px)] right-5 [z-index:2400] flex flex-col gap-3 [width:min(420px,_calc(100vw_-_40px))] pointer-events-none [max-height:calc(100dvh_-_var(--app-header-height,_56px)_-_24px)] overflow-y-auto;
}

.gate-notif {
  @apply dialog-surface pointer-events-auto rounded-control [padding:14px_16px_12px] [border:1px_solid_var(--border)] shadow-popover;
}

/* AI 判危险（等待放行）用 error 色调；AI 判安全（已放行可否决）用 warning 色调 */
.gate-notif--block {
  @apply [border-left:4px_solid_var(--destructive)];
}

.gate-notif--allow {
  @apply [border-left:4px_solid_var(--warning)];
}

.gate-notif__head {
  @apply flex items-center gap-2;
}

.gate-notif__title {
  @apply font-semibold [font-size:0.95rem];
}

.gate-notif__meta {
  @apply ml-auto [font-size:0.75rem] opacity-72 whitespace-nowrap;
}

.gate-notif__command {
  @apply [margin:10px_0_8px] [padding:8px_10px] rounded-badge [background:color-mix(in_srgb,_var(--surface-variant)_50%,_transparent)] [font-family:'Cascadia_Code',_'JetBrains_Mono',_Consolas,_monospace] [font-size:0.8rem] whitespace-pre-wrap [word-break:break-all] max-h-30 overflow-y-auto;
}

.gate-notif__reason {
  @apply [font-size:0.78rem] opacity-82 mb-2;
}

.gate-notif__actions {
  @apply flex gap-2 flex-wrap;
}

.gate-notif__progress {
  @apply mt-2.5;
}

/* 进出动画 */
.gate-notif-enter-active,
.gate-notif-leave-active {
  @apply [transition:all_220ms_ease];
}

.gate-notif-enter-from,
.gate-notif-leave-to {
  @apply opacity-0 [transform:translateX(24px)];
}

@media (max-width: 600px) {
  .gate-notif-stack {
    @apply right-2 left-2 w-auto;
  }
}
</style>
