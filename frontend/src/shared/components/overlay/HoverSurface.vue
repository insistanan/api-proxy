<template>
  <PopoverRoot :open="isOpen" @update:open="!$event && close()">
    <PopoverAnchor as-child>
      <div
        ref="anchor"
        v-bind="$attrs"
        class="hover-surface"
        :class="{ 'is-open': isOpen }"
        @pointerenter="pointerEnter"
        @pointerleave="scheduleClose"
        @pointerdown="pointerDown"
        @focusin="focusEnter"
        @focusout="focusLeave"
        @keydown="triggerKeyDown"
      >
        <slot name="trigger" :open="isOpen" :show="show" :close="close" :panel-id="panelId"></slot>
      </div>
    </PopoverAnchor>
    <PopoverPortal>
      <PopoverContent
        ref="panel"
        as-child
        :align="align"
        side="bottom"
        :side-offset="overlapTrigger ? -anchorHeight : sideOffset"
        :side-flip="false"
        :collision-padding="12"
        hide-when-detached
        @pointerenter="cancelClose"
        @pointerleave="scheduleClose"
        @focusin="focusEnter"
        @focusout="focusLeave"
        @open-auto-focus.prevent
        @close-auto-focus.prevent
        @interact-outside="interactOutside"
        @escape-key-down.prevent="escape"
      >
        <div
          :id="panelId"
          :role="role"
          :aria-label="label"
          aria-labelledby=""
          class="hover-surface-panel menu-surface"
          :class="panelClass"
        >
          <slot name="panel" :close="close"></slot>
        </div>
      </PopoverContent>
    </PopoverPortal>
  </PopoverRoot>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, useId } from 'vue'
import { PopoverRoot, PopoverAnchor, PopoverContent, PopoverPortal } from 'reka-ui'
import { closeAllMenus, hasActiveModal, registerMenuCloser } from '@/shared/ui/overlay/context'

defineOptions({ inheritAttrs: false })
const props = withDefaults(
  defineProps<{
    label: string
    role?: 'dialog' | 'menu'
    align?: 'start' | 'end'
    sideOffset?: number
    overlapTrigger?: boolean
    openDelay?: number
    closeDelay?: number
    panelClass?: string
  }>(),
  { role: 'menu', align: 'start', sideOffset: 8, openDelay: 100, closeDelay: 220 }
)

const anchor = ref<HTMLElement>()
const panel = ref<{ $el: HTMLElement }>()
const panelId = useId()
const isOpen = ref(false)
const anchorHeight = ref(0)
let opening: ReturnType<typeof setTimeout> | undefined
let closing: ReturnType<typeof setTimeout> | undefined
let restoringFocus = false
let keyboardFocus = false
let pressing = false
const unregister = registerMenuCloser(close)

function cancelClose() {
  clearTimeout(closing)
  closing = undefined
}
function clearTimers() {
  clearTimeout(opening)
  opening = undefined
  cancelClose()
}
function close() {
  clearTimers()
  isOpen.value = false
  keyboardFocus = false
}
function show() {
  clearTimers()
  if (hasActiveModal()) return
  if (!isOpen.value) closeAllMenus(close)
  anchorHeight.value = anchor.value?.getBoundingClientRect().height ?? 0
  isOpen.value = true
}
function pointerEnter(event: PointerEvent) {
  if (event.pointerType === 'touch') return
  cancelClose()
  if (!isOpen.value && opening === undefined) opening = setTimeout(show, props.openDelay)
}
// 鼠标按下到抬起之间不展开面板：面板若在此时盖住触发器，抬起会落在面板上，这次点击就丢了。
function pointerDown(event: PointerEvent) {
  if (event.pointerType === 'touch' || isOpen.value) return
  pressing = true
  clearTimeout(opening)
  opening = undefined
  window.addEventListener('pointerup', release, { once: true })
  window.addEventListener('pointercancel', release, { once: true })
}
function release() {
  pressing = false
  window.removeEventListener('pointerup', release)
  window.removeEventListener('pointercancel', release)
}
function scheduleClose() {
  clearTimers()
  if (!keyboardFocus) closing = setTimeout(close, props.closeDelay)
}
function contains(target: unknown) {
  return target instanceof Element && (anchor.value?.contains(target) || panel.value?.$el.contains(target))
}
function focusEnter(event: Event) {
  if (restoringFocus || pressing) return
  if (event.currentTarget === anchor.value && !isOpen.value) return
  keyboardFocus = event.target instanceof Element && event.target.matches(':focus-visible')
  show()
}
function focusLeave(event: FocusEvent) {
  if (contains(event.relatedTarget)) return
  keyboardFocus = false
  scheduleClose()
}
function interactOutside(event: Event) {
  if (contains(event.target)) event.preventDefault()
}
function escape() {
  restoringFocus = true
  anchor.value?.querySelector<HTMLElement>('[data-hover-trigger]')?.focus()
  close()
  restoringFocus = false
}
async function triggerKeyDown(event: KeyboardEvent) {
  if (event.isComposing || event.defaultPrevented) return
  if (event.key === 'Escape') {
    event.preventDefault()
    escape()
    return
  }
  if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && !(event.key === 'Tab' && !event.shiftKey && isOpen.value))
    return
  event.preventDefault()
  show()
  await nextTick()
  const items = panel.value?.$el.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), [tabindex="0"]')
  const index = event.key === 'ArrowUp' ? (items?.length ?? 1) - 1 : 0
  items?.[index]?.focus()
}
onBeforeUnmount(() => {
  clearTimers()
  release()
  unregister()
})
</script>

<style>
.hover-surface-panel {
  z-index: 1201;
  max-width: min(calc(100vw - 24px), var(--reka-popover-content-available-width));
  max-height: var(--reka-popover-content-available-height);
  overflow: auto;
  overscroll-behavior: contain;
  border: 1px solid var(--border);
  border-radius: var(--radius-card);
  color: var(--popover-foreground);
  box-shadow: var(--shadow-popover);
  outline: none;
  transform-origin: var(--reka-popover-content-transform-origin);
}
.hover-surface-panel[data-state='open'] {
  animation: hover-surface-in 160ms cubic-bezier(0.2, 0.75, 0.25, 1);
}
.hover-surface-panel[data-state='closed'] {
  animation: hover-surface-out 110ms ease-in;
  pointer-events: none;
}
@keyframes hover-surface-in {
  from {
    opacity: 0;
    transform: translateY(-3px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@keyframes hover-surface-out {
  to {
    opacity: 0;
    transform: translateY(-2px);
  }
}
@media (prefers-reduced-motion: reduce) {
  .hover-surface-panel[data-state] {
    animation: none;
  }
}
</style>
