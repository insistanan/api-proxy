<template>
  <DropdownMenuRoot :open="open" @update:open="handleOpenChange"
    ><DropdownMenuTrigger as-child><slot name="activator"></slot></DropdownMenuTrigger
    ><DropdownMenuPortal
      ><DropdownMenuContent
        :side-offset="6"
        align="end"
        :collision-padding="{ top: 12, right: 12, bottom: 12, left: 12 }"
        loop
        avoid-collisions
        class="menu-surface z-[200015] max-h-(--reka-dropdown-menu-content-available-height) min-w-[min(10rem,var(--reka-dropdown-menu-content-available-width))] max-w-(--reka-dropdown-menu-content-available-width) overflow-auto overscroll-contain rounded-card border border-border p-1 text-popover-foreground shadow-popover"
        :style="
          maxWidth ? { maxWidth: `min(${maxWidth}px, var(--reka-dropdown-menu-content-available-width))` } : undefined
        "
        ><slot></slot></DropdownMenuContent></DropdownMenuPortal
  ></DropdownMenuRoot>
</template>
<script setup lang="ts">
import { inject, onBeforeUnmount, provide, ref } from 'vue'
import { DropdownMenuRoot, DropdownMenuTrigger, DropdownMenuPortal, DropdownMenuContent } from 'reka-ui'
import { dialogContextKey, hasActiveModal, menuKey, registerMenuCloser } from '@/shared/ui/overlay/context'
defineProps<{ maxWidth?: string | number; closeOnContentClick?: boolean }>()
provide(menuKey, true)
const insideDialog = inject(dialogContextKey, false)
const open = ref(false)
const unregister = registerMenuCloser(() => {
  open.value = false
})
onBeforeUnmount(unregister)
function handleOpenChange(next: boolean) {
  if (next && !insideDialog && hasActiveModal()) {
    open.value = false
    return
  }
  open.value = next
}
</script>
