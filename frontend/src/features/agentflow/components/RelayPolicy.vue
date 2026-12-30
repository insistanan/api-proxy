<template>
  <details class="w-full border-t border-border/70 pt-2" @toggle="onToggle">
    <summary class="cursor-pointer font-medium">原生会话接力设置</summary>
    <p class="mt-2 text-muted-foreground">
      更改即时保存。历史共享对正在接力的任务也生效，其他设置仅影响新建的原生编排。
    </p>
    <div v-if="policy" class="mt-2 grid gap-3 md:grid-cols-2">
      <div v-for="option in options" :key="option.field">
        <UiSwitch
          :model-value="policy[option.field]"
          :label="option.label"
          :disabled="busy || !!error"
          @update:model-value="save(option.field, $event)"
        />
        <p class="leading-5 text-muted-foreground">{{ option.hint }}</p>
      </div>
    </div>
    <p v-if="error" role="alert" class="mt-2 text-destructive">
      {{ error }}
      <UiButton size="small" variant="text" :disabled="busy" @click="load">重新读取</UiButton>
    </p>
    <p v-else-if="busy" role="status" class="mt-2">{{ policy ? '正在保存…' : '正在读取…' }}</p>
  </details>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import type { AgentRelayPolicy } from '@/types/agent-flow'

const options = [
  {
    field: 'naturalRelay',
    label: '授权 OpenCode 自动接力',
    hint: '无需点选技能即可交给一个新会话，完成后可回原会话验收。本条消息可指定客户端、完整模型 ID 和思考等级。只指定模型时使用 OpenCode。智能体可能误判，任务可能修改文件并产生费用。'
  },
  {
    field: 'autoResume',
    label: '自动继续受管任务',
    hint: '每隔 30 秒在原会话继续，临时服务错误最多 2 次，缺少交付时最多提醒 1 次。每个任务总计不超过 2 次，可能产生费用。'
  },
  {
    field: 'shareHistory',
    label: '共享接力文字历史',
    hint: '允许按需接力的直接下游读取上游 OpenCode 会话截至交接时的文字历史，可能包含敏感内容并发送给目标模型。关闭后停止后续读取，已发送内容无法撤回。'
  },
  {
    field: 'shareImages',
    label: '允许共享本条图片',
    hint: '允许需要看图的直接下游接收本次登记消息中的图片。图片可能发送给其他模型服务，请避免包含敏感信息。'
  }
] as const

const policy = ref<AgentRelayPolicy>()
const error = ref('')
const busy = ref(false)
const controller = new AbortController()
onBeforeUnmount(() => controller.abort())

function onToggle(event: Event) {
  if ((event.currentTarget as HTMLDetailsElement).open && !policy.value && !busy.value) void load()
}

async function load() {
  busy.value = true
  error.value = ''
  try {
    policy.value = await agentFlowApi.relayPolicy(controller.signal)
  } catch (cause) {
    error.value = apiErrorText(cause, '读取接力设置失败')
  } finally {
    busy.value = false
  }
}

async function save(field: keyof AgentRelayPolicy, enabled: boolean) {
  if (!policy.value || busy.value || error.value) return
  busy.value = true
  try {
    policy.value = await agentFlowApi.setRelayPolicy(policy.value, field, enabled, controller.signal)
  } catch (cause) {
    error.value =
      cause instanceof ApiError && cause.committed
        ? '接力设置已保存，请重新读取生效值。'
        : apiErrorText(cause, '未能确认接力设置，请重新读取。')
  } finally {
    busy.value = false
  }
}
</script>
