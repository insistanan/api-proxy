<template>
  <div ref="root" class="inline-flex flex-wrap items-center gap-1" @click.stop @keydown.stop>
    <span>分支</span>
    <template v-if="editing">
      <strong :title="title">{{ active ?? '—' }} /</strong>
      <UiInput
        v-model="draft"
        class="w-20"
        type="number"
        min="1"
        step="1"
        aria-label="渠道分支并发上限"
        :disabled="saving"
        :error="!!error"
        @blur="save(false)"
        @keydown.enter.prevent="save(true)"
        @keydown.esc.prevent="cancel"
      />
      <span v-if="saving" class="text-muted-foreground">保存中…</span>
      <span v-if="error" class="basis-full text-destructive" role="alert">{{ error }}</span>
    </template>
    <button
      v-else
      type="button"
      class="cursor-pointer rounded px-1 hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
      :title="`${title} 点击设置分支并发上限${channel.builtinProvider ? '（同步到四个协议）' : ''}。`"
      :aria-label="`设置渠道分支并发上限，当前 ${limit}`"
      @click="edit"
    >
      <strong>{{ active ?? '—' }} / {{ limit }}</strong>
    </button>
    <span
      v-for="state in sharedBadges"
      :key="state.key"
      class="inline-flex max-w-full flex-wrap items-center gap-x-1 rounded px-1 text-xs"
      :class="state.cooling ? 'bg-warning/10 text-warning' : 'text-muted-foreground'"
      :title="state.title"
    >
      <span>上游 {{ state.running }}/{{ state.limit }}</span>
      <span v-if="state.queued">· 排队 {{ state.queued }}</span>
      <template v-if="state.cooling">
        <span>· 429 冷却 {{ state.remainingSeconds }}s</span>
        <UiButton
          v-if="state.cooldownId"
          size="x-small"
          variant="tonal"
          color="warning"
          class="cursor-pointer pointer-coarse:min-h-11"
          :aria-label="`跳过 ${channel.name} ${state.baseUrl} Key ${state.keyIndex + 1} 的本次 429 冷却`"
          title="仅跳过共享此上游的渠道当前的限流等待。模型满载时仍需等待。"
          :loading="pendingSkips.has(state.cooldownId)"
          @click.stop="skipCooldown(state.cooldownId)"
        >
          跳过本次
        </UiButton>
      </template>
    </span>
    <UiSwitch
      v-if="showIgnore429"
      :model-value="!!channel.ignore429"
      :loading="saving429"
      :disabled="awaitingRefresh || !channel.id"
      label="无视 429"
      :aria-label="`${channel.name} 无视 429`"
      title="跳过本渠道的 429 冷却。临时限流时持续重试，直到成功、取消或超时。429 不触发熔断。"
      @update:model-value="setIgnore429"
    />
  </div>
</template>

<script setup lang="ts">
import { errorMessage } from '@/shared/utils/errors'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { channelApiByType, channelsApi } from '@/api/channels'
import type { ApiTab, Channel } from '@/types'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { formatDateTime } from '@/shared/utils/datetime'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import { useFreeChannelsStore } from '@/features/channels/stores/freeChannels'
import { isPositiveInteger } from '@/features/channels/utils/branchConcurrency'

const props = defineProps<{
  channel: Channel
  kind: ApiTab
  active?: number
  title: string
  shared?: NonNullable<Channel['metrics']>['sharedConcurrency']
}>()
const emit = defineEmits<{ refresh: []; success: [message: string]; error: [message: string] }>()
const free = useFreeChannelsStore()
const root = ref<HTMLElement>()
const limit = ref(props.channel.maxBranchConcurrency)
const draft = ref<string | number | null>(limit.value)
const editing = ref(false)
const saving = ref(false)
const error = ref('')
let submitted: number | undefined

const pendingSkips = ref(new Set<string>())
const saving429 = ref(false)
const awaitingRefresh = ref(false)
// 配置没变时渠道对象会被复用，仪表盘仍会替换共享并发快照。
watch([() => props.channel, () => props.shared], () => {
  awaitingRefresh.value = false
})

async function setIgnore429(value: boolean) {
  const { id, index, builtinProvider } = props.channel
  if (!id || builtinProvider || saving429.value || awaitingRefresh.value) return
  saving429.value = true
  try {
    await channelApiByType(props.kind).updateChannel(index, { ignore429: value }, id)
    emit('success', value ? '已开启无视 429' : '已恢复 429 冷却')
  } catch (cause) {
    if (cause instanceof Error && cause.name === 'AbortError') return
    if (cause instanceof ApiError && !cause.committed) {
      emit('error', cause.message)
      if (cause.status !== 409) return
    } else {
      const status = cause instanceof ApiError ? '配置已写入' : '保存结果未知'
      emit('error', `${status}，请刷新核对，勿重复提交：${apiErrorText(cause)}`)
    }
  } finally {
    saving429.value = false
  }
  awaitingRefresh.value = true
  emit('refresh')
}

async function skipCooldown(cooldownId?: string) {
  if (!cooldownId || pendingSkips.value.has(cooldownId)) return
  pendingSkips.value.add(cooldownId)
  try {
    await channelsApi.skipUpstreamCooldown({ cooldownId })
    emit('success', '已跳过本次 429 冷却')
  } catch (cause) {
    if (cause instanceof Error && cause.name === 'AbortError') return
    if (cause instanceof ApiError) {
      emit('error', cause.message)
      if (cause.status !== 409) return
    } else {
      emit('error', `未能确认冷却状态，请刷新核对：${apiErrorText(cause)}`)
    }
  } finally {
    pendingSkips.value.delete(cooldownId)
  }
  emit('refresh')
}

const now = ref(Date.now())
let cooldownTimer: ReturnType<typeof setTimeout> | undefined

function clearCooldownTimer() {
  if (cooldownTimer !== undefined) clearTimeout(cooldownTimer)
  cooldownTimer = undefined
}

function updateCooldownClock() {
  clearCooldownTimer()
  now.value = Date.now()
  if (document.hidden) return
  if (props.channel.ignore429) return
  const remaining = (props.shared ?? [])
    .map(state => (state.cooldownUntil ?? 0) - now.value)
    .filter(duration => duration > 0)
  // 仅在存在冷却时更新显示；以最近的秒数变化或到期点唤醒，不请求 dashboard。
  if (remaining.length) {
    const delay = Math.min(...remaining.map(duration => duration % 1000 || 1000))
    cooldownTimer = setTimeout(updateCooldownClock, delay)
  }
}

onMounted(() => {
  watch([() => props.channel.ignore429, () => props.shared], updateCooldownClock, { immediate: true })
  document.addEventListener('visibilitychange', updateCooldownClock)
})
onBeforeUnmount(() => {
  clearCooldownTimer()
  document.removeEventListener('visibilitychange', updateCooldownClock)
})

const sharedBadges = computed(() =>
  (props.shared ?? []).map(state => {
    const remainingSeconds = Math.max(0, Math.ceil(((state.cooldownUntil ?? 0) - now.value) / 1000))
    const cooling = remainingSeconds > 0 && !props.channel.ignore429
    return {
      key: `${state.baseUrl}:${state.protocol}:${state.keyIndex}`,
      ...state,
      cooling,
      remainingSeconds,
      title: `${state.baseUrl} · ${state.protocol} · Key ${state.keyIndex + 1}；本地共享并发，包含同上游其他渠道及辅助调用，不代表服务商剩余容量。配置上限 ${props.channel.maxConcurrency}，共享生效上限 ${state.limit}。${cooling && state.cooldownUntil ? ` 上游返回 HTTP 429，当前共享冷却至 ${formatDateTime(state.cooldownUntil)}。` : ''}`
    }
  })
)

const showIgnore429 = computed(
  () =>
    !props.channel.builtinProvider &&
    (props.channel.ignore429 ||
      sharedBadges.value.some(state => state.cooling) ||
      saving429.value ||
      awaitingRefresh.value)
)

watch(
  () => props.channel.maxBranchConcurrency,
  value => {
    limit.value = value
  }
)

async function edit() {
  draft.value = limit.value
  error.value = ''
  submitted = undefined
  editing.value = true
  await nextTick()
  const input = root.value?.querySelector('input')
  input?.focus()
  input?.select()
}

function cancel() {
  if (!saving.value) editing.value = false
}

async function save(explicit: boolean) {
  if (!editing.value || saving.value) return
  if (!isPositiveInteger(draft.value)) {
    error.value = '请输入大于零的整数'
    return
  }
  const value = Number(draft.value)
  if (value === limit.value) {
    editing.value = false
    return
  }
  // Enter 后的失焦、以及失败后的失焦不会再次提交；可修正数字或按 Enter 重试。
  if (!explicit && submitted === value) return
  submitted = value
  saving.value = true
  error.value = ''
  try {
    if (props.channel.builtinProvider) await free.setBranchConcurrency(value)
    else {
      if (!props.channel.id) throw new Error('操作目标缺少稳定渠道 ID，请刷新后重试')
      await channelApiByType(props.kind).updateChannel(
        props.channel.index,
        { maxBranchConcurrency: value },
        props.channel.id
      )
    }
    limit.value = value
    editing.value = false
    emit('refresh')
    emit('success', `分支并发上限已设为 ${value}`)
  } catch (cause) {
    const message = errorMessage(cause)
    if (cause instanceof ApiError && cause.committed) {
      editing.value = false
      emit('refresh')
      emit('error', `配置已写入，请刷新核对，勿重复提交：${message}`)
    } else if (props.channel.builtinProvider && free.reloadRequired) {
      error.value = `请先刷新免费分组配置，核对分支上限。${message}`
    } else {
      error.value = `保存失败：${message}。可修正数字或按 Enter 重试。`
    }
  } finally {
    saving.value = false
  }
}
</script>
