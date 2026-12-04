<template>
  <DialogRoot
    :open="modelValue"
    @update:open="
      value => {
        if (!persistent || value) emit('update:modelValue', value)
      }
    "
  >
    <DialogTrigger v-if="$slots.activator" as-child><slot name="activator" :props="{}"></slot></DialogTrigger>
    <DialogPortal>
      <DialogOverlay class="fixed inset-0 bg-black/28" :class="fullscreen ? 'z-[199990]' : 'z-[200000]'" />
      <DialogContent
        :aria-describedby="undefined"
        :class="
          cn(
            'ui-dialog dialog-surface fixed text-popover-foreground outline-none [&>.ui-card]:border-0 [&>.ui-card]:bg-transparent [&>.ui-card]:shadow-none',
            fullscreen ? 'ui-dialog--fullscreen inset-0 z-[199991] h-dvh overflow-hidden' : 'z-[200001] overflow-auto border border-border shadow-dialog',
            !fullscreen && (drawer
              ? 'ui-dialog--drawer inset-y-0 right-0 h-dvh w-[min(1120px,90vw)]'
              : 'top-1/2 left-1/2 max-h-(--dialog-max-height) w-[calc(100%_-_2rem)] -translate-x-1/2 -translate-y-1/2 rounded-dialog'),
            $attrs.class as string
          )
        "
        :style="drawer || fullscreen ? undefined : { maxWidth: width }"
        @escape-key-down="guard"
        @interact-outside="guard"
        @close-auto-focus="restoreFocus"
      >
        <DialogTitle v-if="!customTitle" class="sr-only">{{ title || $attrs['aria-label'] || '对话框' }}</DialogTitle>
        <slot></slot>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>
<script setup lang="ts">
import { computed, onBeforeUnmount, provide, watch } from 'vue'
import { DialogRoot, DialogTrigger, DialogPortal, DialogOverlay, DialogContent, DialogTitle } from 'reka-ui'
import { cn } from '@/shared/utils/classes'
import { dialogContextKey, enterModal, leaveModal } from '@/shared/ui/overlay/context'
defineOptions({ inheritAttrs: false })
const props = defineProps<{
  modelValue?: boolean
  persistent?: boolean
  maxWidth?: string | number
  drawer?: boolean
  fullscreen?: boolean
  title?: string
  customTitle?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
provide(dialogContextKey, true)
let modalEntered = false
const syncModalState = (open: boolean) => {
  if (open && !modalEntered) {
    modalEntered = true
    enterModal()
  } else if (!open && modalEntered) {
    modalEntered = false
    leaveModal()
  }
}
const width = computed(() =>
  props.maxWidth ? (/^\d+$/.test(String(props.maxWidth)) ? `${props.maxWidth}px` : String(props.maxWidth)) : '640px'
)
function guard(event: Event) {
  if (props.persistent) event.preventDefault()
}
let previousFocus: HTMLElement | null = null
watch(
  () => props.modelValue,
  open => {
    syncModalState(Boolean(open))
    if (open && typeof document !== 'undefined')
      previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  },
  { flush: 'sync', immediate: true }
)
onBeforeUnmount(() => {
  syncModalState(false)
})
function restoreFocus(event: Event) {
  if (!previousFocus?.isConnected) return
  event.preventDefault()
  previousFocus.focus()
  previousFocus = null
}
</script>

<style>
.ui-dialog {
  --dialog-max-height: min(90dvh, calc(100dvh - 2rem - env(safe-area-inset-top) - env(safe-area-inset-bottom)));
}
.ui-dialog:has(> .app-dialog, > .dialog-card-shell) { overflow: hidden; }
.ui-dialog--drawer { --dialog-max-height: 100dvh; }
/* 全屏阅读层低于普通详情弹窗、下拉菜单和 JSON 抽屉。 */
.ui-dialog--fullscreen { --dialog-max-height: 100dvh; background-color: var(--background); }
.ui-dialog > .ui-card { max-height: var(--dialog-max-height); background-color: transparent; background-image: none; backdrop-filter: none; box-shadow: none; border: 0; }
</style>
