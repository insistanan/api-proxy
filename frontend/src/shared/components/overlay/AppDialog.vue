<template>
  <UiDialog
    :model-value="modelValue"
    :max-width="widths[size]"
    :title="title"
    custom-title
    :persistent="busy || confirm?.loading"
    :fullscreen="fullscreen"
    @update:model-value="toggle"
  >
    <UiCard class="app-dialog" :class="{ 'app-dialog--fullscreen': fullscreen }">
      <header class="app-dialog__head">
        <div class="app-dialog__heading">
          <DialogTitle as="h2">{{ title }}</DialogTitle>
          <p v-if="description">{{ description }}</p>
        </div>
        <div class="app-dialog__head-actions">
          <slot name="header-actions"></slot>
          <UiButton
            v-if="!fullscreen"
            icon="mdi-close"
            variant="text"
            size="small"
            :aria-label="`关闭${title}`"
            :disabled="busy || confirm?.loading"
            @click="toggle(false)"
          />
        </div>
      </header>
      <hr class="border-0 border-t border-border" />
      <div class="app-dialog__body"><slot></slot></div>
      <template v-if="$slots.actions || confirm">
        <hr class="border-0 border-t border-border" />
        <footer class="app-dialog__actions">
          <slot name="actions">
            <template v-if="confirm">
              <UiButton variant="text" :disabled="busy || confirm?.loading" @click="toggle(false)">{{
                cancelText
              }}</UiButton>
              <UiButton
                :color="confirm.color ?? 'primary'"
                :disabled="busy || confirm.disabled"
                :loading="confirm.loading || busy"
                :prepend-icon="confirm.icon"
                :variant="confirm.variant"
                @click="emit('confirm')"
                >{{ confirm.text }}</UiButton
              >
            </template>
          </slot>
        </footer>
      </template>
    </UiCard>
  </UiDialog>
</template>

<script setup lang="ts">
import { DialogTitle } from 'reka-ui'
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'
// 普通弹窗提供关闭按钮；全屏时由调用方提供返回入口。
// 未进行中的操作允许点击空白或按 Esc 关闭；busy 为真时锁定，避免中断保存。
const props = withDefaults(
  defineProps<{
    modelValue: boolean
    title: string
    description?: string
    size?: 'sm' | 'md' | 'lg' | 'xl'
    busy?: boolean
    fullscreen?: boolean
    confirm?: { text: string; disabled?: boolean; loading?: boolean; color?: string; icon?: string; variant?: string }
    cancelText?: string
    cancelAction?: () => unknown
  }>(),
  {
    size: 'md',
    busy: false,
    cancelText: '取消'
  }
)

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  'update:fullscreen': [value: boolean]
  confirm: []
}>()

const widths = { sm: 440, md: 640, lg: 900, xl: 1200 } as const

function toggle(value: boolean) {
  if (!value && (props.busy || props.confirm?.loading)) return
  if (!value && props.fullscreen) emit('update:fullscreen', false)
  else if (!value && props.cancelAction) props.cancelAction()
  else emit('update:modelValue', value)
}
</script>

<style scoped>
@reference "@/styles/index.css";

.app-dialog {
  @apply flex min-h-0 flex-col overflow-hidden [max-height:var(--dialog-max-height)];
}
.app-dialog--fullscreen {
  @apply h-full rounded-none;
}
.app-dialog--fullscreen .app-dialog__head {
  padding-top: max(16px, env(safe-area-inset-top));
}
.app-dialog--fullscreen .app-dialog__body {
  padding-bottom: max(1rem, env(safe-area-inset-bottom));
}
.app-dialog > hr {
  @apply shrink-0;
}
.app-dialog__head {
  @apply flex shrink-0 flex-wrap items-start justify-between gap-3 [padding:20px_16px_18px_24px];
}
.app-dialog__heading {
  @apply min-w-0 [flex:1_1_180px];
}
h2 {
  @apply m-0 line-clamp-2 text-foreground [font-size:1.0625rem] font-semibold [line-height:1.4] [letter-spacing:-0.01em];
}
p {
  @apply [margin:6px_0_0] line-clamp-2 text-muted-foreground [font-size:0.8125rem] [line-height:1.6];
}
.app-dialog__head-actions {
  @apply flex flex-wrap items-center justify-end max-w-full gap-1 [margin-top:-4px];
}
.app-dialog__body {
  @apply [flex:1_1_auto] min-h-0 [padding:20px_24px] overflow-y-auto overscroll-contain;
}
.app-dialog__actions {
  @apply flex shrink-0 flex-wrap items-center justify-end gap-2 bg-muted/20 max-h-[32dvh] overflow-auto [padding:14px_24px_max(14px,_env(safe-area-inset-bottom))];
}
@media (max-width: 600px) {
  .app-dialog__head {
    @apply [padding:16px_8px_14px_16px];
  }
  .app-dialog__body {
    @apply p-4;
  }
  .app-dialog__actions {
    @apply [padding:12px_16px];
  }
}
</style>
