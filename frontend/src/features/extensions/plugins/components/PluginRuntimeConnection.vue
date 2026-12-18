<template>
  <section class="space-y-3 rounded-card border border-border p-4">
    <div class="flex flex-wrap items-center gap-3">
      <strong class="flex-1">{{
        runtime?.connected ? `已连接 · ${runtime.address}` : '连接运行中的 DSH'
      }}</strong><UiButton
        v-if="runtime?.connected"
        size="small"
        variant="text"
        :disabled="busy"
        @click="emit('disconnect')"
        >断开连接</UiButton
      >
    </div>
    <p class="text-xs text-muted-foreground">
      连接后可查看实时加载状态并执行兼容性检查与更新恢复；运行中的实例与本地配置方案独立管理。
    </p>
    <form v-if="!runtime?.connected" class="flex flex-wrap items-end gap-3" @submit.prevent="emit('connect')">
      <UiInput
        v-model.trim="runtimeAddress"
        label="运行中的 DSH 地址"
        placeholder="http://127.0.0.1:端口"
        autocomplete="off"
        class="min-w-60 flex-1"
        :disabled="busy"
      />
      <UiInput
        v-model="runtimeToken"
        type="password"
        label="DSH 连接令牌"
        autocomplete="off"
        class="min-w-60 flex-1"
        :disabled="busy"
      />
      <UiButton type="submit" variant="tonal" :loading="connecting" :disabled="busy || !runtimeAddress || !runtimeToken"
        >连接</UiButton
      >
    </form>
    <p class="text-xs text-muted-foreground">
      从 DSH 启动日志中的本地连接链接获取地址与令牌。令牌仅在本次会话期间有效，闲置 30 分钟后失效，DSH
      重启后需重新连接。
    </p>
    <UiAlert v-if="runtime?.error" type="error"
      >{{ runtime.error }}。请核对实例是否仍在运行；重启后断开并重新连接。</UiAlert
    >
    <UiAlert v-if="runtime?.unconfirmed" type="error"
      >操作 {{ runtime.unconfirmed }} 的结果未能确认，后续变更已暂停。请在 DSH 中确认状态并重启后重新连接。</UiAlert
    >
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import type { PluginRuntime } from '@/types/agent-plugins'

defineProps<{ runtime?: PluginRuntime; busy: boolean; connecting: boolean }>()
const runtimeAddress = defineModel<string>('address', { required: true })
const runtimeToken = defineModel<string>('token', { required: true })
const emit = defineEmits<{ connect: []; disconnect: [] }>()
</script>
