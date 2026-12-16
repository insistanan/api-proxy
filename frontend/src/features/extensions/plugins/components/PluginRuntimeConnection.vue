<template>
  <section class="space-y-3 rounded-card border border-border p-4">
    <div class="flex flex-wrap items-center gap-3">
      <strong class="flex-1">{{ runtime?.connected ? `已连接 · ${runtime.address}` : '连接运行中的 DSH' }}</strong
      ><UiButton v-if="runtime?.connected" size="small" variant="text" :disabled="busy" @click="emit('disconnect')"
        >断开连接</UiButton
      >
    </div>
    <p class="text-xs text-muted-foreground">
      连接后读取实时加载状态，并使用原生兼容性检查和更新恢复。实例未提供 profile 标识，此处与磁盘 profile 独立管理。
    </p>
    <form v-if="!runtime?.connected" class="flex flex-wrap items-end gap-3" @submit.prevent="emit('connect')">
      <UiInput
        v-model.trim="runtimeAddress"
        label="后端机器上的 DSH 地址"
        placeholder="http://127.0.0.1:端口"
        autocomplete="off"
        class="min-w-60 flex-1"
        :disabled="busy"
      />
      <UiInput
        v-model="runtimeToken"
        type="password"
        label="DSH 启动连接凭据（token）"
        autocomplete="off"
        class="min-w-60 flex-1"
        :disabled="busy"
      />
      <UiButton type="submit" variant="tonal" :loading="connecting" :disabled="busy || !runtimeAddress || !runtimeToken"
        >连接</UiButton
      >
    </form>
    <p class="text-xs text-muted-foreground">
      从 DSH 启动时的本机连接链接取得地址与 token。凭据仅用于当前后端内存连接，闲置 30 分钟失效；DSH 重启后重新连接。
    </p>
    <UiAlert v-if="runtime?.error" type="error"
      >{{ runtime.error }}。请核对实例是否仍在运行；重启后断开并重新连接。</UiAlert
    >
    <UiAlert v-if="runtime?.unconfirmed" type="error"
      >原生请求 {{ runtime.unconfirmed }} 的最终结果未确认，后续变更已暂停。请在原生端核对并停止、重新启动
      DSH，再断开并重新连接。</UiAlert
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
