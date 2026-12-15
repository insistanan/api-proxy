<template>
  <Teleport to="#header-return">
    <button
      v-if="canScrollToTop"
      type="button"
      class="header-tool grid size-9 place-items-center"
      title="返回顶部"
      aria-label="返回顶部"
      @click="scrollToTop"
    >
      <UiIcon icon="mdi-arrow-collapse-up" :size="18" />
    </button>
  </Teleport>
  <ChannelEditorDialog v-if="dialogStore.showAddChannelModal" />
  <ChannelSearchDialog v-if="searchOpen" v-model="searchOpen" />
</template>

<script setup lang="ts">
import { defineAsyncComponent, onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useDialogStore } from '@/features/channels/stores/dialog'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { acceptsPageShortcut } from '@/shared/ui/overlay/context'
import { scrollKeyForRoute, scrollToTopSmooth } from '@/router/scrollMemory'

const ChannelEditorDialog = defineAsyncComponent(
  () => import('@/features/channels/components/form/ChannelEditorDialog.vue')
)
const ChannelSearchDialog = defineAsyncComponent(
  () => import('@/features/channels/components/dashboard/ChannelSearchDialog.vue')
)
const route = useRoute()
const dialogStore = useDialogStore()

const canScrollToTop = ref(false)
const searchOpen = ref(false)

function updateScrollPosition() {
  canScrollToTop.value = window.scrollY > 360
}

function scrollToTop() {
  document.getElementById('main-content')?.focus({ preventScroll: true })
  scrollToTopSmooth(scrollKeyForRoute(route))
}

function handleGlobalShortcut(event: KeyboardEvent) {
  if (
    (event.ctrlKey || event.metaKey) &&
    !event.altKey &&
    !event.shiftKey &&
    event.key.toLowerCase() === 'k' &&
    acceptsPageShortcut(event)
  ) {
    event.preventDefault()
    searchOpen.value = true
  }
}

onMounted(() => {
  updateScrollPosition()
  window.addEventListener('scroll', updateScrollPosition, { passive: true })
  window.addEventListener('keydown', handleGlobalShortcut)
})

onUnmounted(() => {
  window.removeEventListener('scroll', updateScrollPosition)
  window.removeEventListener('keydown', handleGlobalShortcut)
  dialogStore.resetDialogState()
})
</script>
