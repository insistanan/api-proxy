<template>
  <DialogRoot :open="modelValue" :modal="modal" @update:open="updateOpen">
    <DialogTrigger v-if="$slots.activator" as-child><slot name="activator"></slot></DialogTrigger>
    <DialogPortal>
      <DialogOverlay v-if="modal" class="fixed inset-0" :class="scrimClass" />
      <DialogContent
        ref="content"
        v-bind="overlay ? contentProps : undefined"
        :aria-describedby="undefined"
        :class="cn(frameClass, overlay && contentClass, $attrs.class as string)"
        :style="frameStyle"
        @escape-key-down="guard"
        @interact-outside="guard"
        @open-auto-focus="guardOpenFocus"
        @close-auto-focus="restoreFocus"
      >
        <DialogTitle v-if="!customTitle" class="sr-only">{{
          overlay ? contentProps?.['aria-label'] || '浮动面板' : title || $attrs['aria-label'] || '对话框'
        }}</DialogTitle>
        <slot></slot>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, provide, ref, watch } from 'vue'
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
  overlay?: boolean
  scrim?: boolean | string
  contentClass?: string
  contentProps?: Record<string, unknown>
  zIndex?: number
  activator?: unknown
}>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
const modal = computed(() => !props.overlay || props.scrim !== false)
const width = computed(() =>
  props.maxWidth ? (/^\d+$/.test(String(props.maxWidth)) ? `${props.maxWidth}px` : String(props.maxWidth)) : '640px'
)
const scrimClass = computed(() =>
  props.overlay ? 'z-[200000] bg-black/45' : props.fullscreen ? 'z-[199990] bg-black/28' : 'z-[200000] bg-black/28'
)
const frameClass = computed(() =>
  props.overlay
    ? cn(
        'ui-overlay fixed z-[200001] outline-none',
        modal.value && 'top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2'
      )
    : cn(
        'ui-dialog dialog-surface fixed text-popover-foreground outline-none [&>.ui-card]:border-0 [&>.ui-card]:bg-transparent [&>.ui-card]:shadow-none',
        props.fullscreen
          ? 'ui-dialog--fullscreen inset-0 z-[199991] h-dvh overflow-hidden'
          : 'z-[200001] overflow-auto border border-border shadow-dialog',
        !props.fullscreen &&
          (props.drawer
            ? 'ui-dialog--drawer inset-y-0 right-0 h-dvh w-full sm:w-[min(1120px,90vw)]'
            : 'top-1/2 left-1/2 max-h-(--dialog-max-height) w-[calc(100%_-_2rem)] -translate-x-1/2 -translate-y-1/2 rounded-dialog')
      )
)
const frameStyle = computed(() =>
  props.overlay
    ? { zIndex: props.zIndex ?? 200001 }
    : props.drawer || props.fullscreen
      ? undefined
      : { maxWidth: width.value }
)

provide(dialogContextKey, true)
let previousFocus: HTMLElement | null = null
const activeModal = computed(() => Boolean(props.modelValue) && modal.value)
watch(
  activeModal,
  (active, wasActive) => {
    if (active) {
      enterModal()
      if (typeof document !== 'undefined') {
        previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
      }
    } else if (wasActive) {
      leaveModal()
    }
  },
  { flush: 'sync', immediate: true }
)
onBeforeUnmount(() => {
  if (activeModal.value) leaveModal()
})

function updateOpen(open: boolean) {
  if (!props.persistent || open) emit('update:modelValue', open)
}
function guard(event: Event) {
  if (props.persistent || (event instanceof KeyboardEvent && event.isComposing)) event.preventDefault()
}
function guardOpenFocus(event: Event) {
  if (props.activator && !modal.value) event.preventDefault()
  else if (!modal.value && document.activeElement instanceof HTMLElement) previousFocus = document.activeElement
}
function restoreFocus(event: Event) {
  if (!previousFocus?.isConnected) return
  if (previousFocus.matches(':disabled,[inert]')) {
    previousFocus = previousFocus.closest<HTMLElement>('[role="dialog"]') ?? document.getElementById('main-content')
    if (!previousFocus) return
  }
  event.preventDefault()
  previousFocus.focus({ preventScroll: true })
  previousFocus = null
}

const content = ref<{ $el: HTMLElement }>()
defineExpose({ contentEl: computed(() => content.value?.$el) })
</script>

<style>
.ui-dialog {
  --dialog-max-height: min(90dvh, calc(100dvh - 2rem - env(safe-area-inset-top) - env(safe-area-inset-bottom)));
}
.ui-dialog:has(> .app-dialog, > .dialog-card-shell) {
  overflow: hidden;
}
.ui-dialog--drawer {
  --dialog-max-height: 100dvh;
}
/* 全屏阅读层低于普通详情弹窗、下拉菜单和 JSON 抽屉。 */
.ui-dialog--fullscreen {
  --dialog-max-height: 100dvh;
  background-color: var(--background);
}
.ui-dialog > .ui-card {
  max-height: var(--dialog-max-height);
  background-color: transparent;
  background-image: none;
  backdrop-filter: none;
  box-shadow: none;
  border: 0;
}
</style>
