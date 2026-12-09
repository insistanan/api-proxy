<template>
  <!-- 取消常驻悬浮球以消除对列表右侧操作图标的遮挡；仅在深度滚动后提供轻量回顶部按钮。 -->
  <Transition name="back-top-fade">
    <button
      v-if="canScrollToTop"
      type="button"
      class="back-to-top"
      :class="{ 'above-sticky-actions': route.name === 'settings' || route.name === 'pi-agent' || isClientRoute }"
      title="返回顶部"
      aria-label="返回顶部"
      @click="scrollToTop"
    >
      <UiIcon icon="mdi-arrow-collapse-up" :size="18" />
    </button>
  </Transition>

  <ChannelEditorDialog v-if="dialogStore.showAddChannelModal" />
  <ChannelSearchDialog v-if="searchOpen" v-model="searchOpen" />
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useDialogStore } from '@/features/channels/stores/dialog'
import UiIcon from '@/shared/ui/icon/Icon.vue'

const ChannelEditorDialog = defineAsyncComponent(() => import('@/features/channels/components/form/ChannelEditorDialog.vue'))
const ChannelSearchDialog = defineAsyncComponent(() => import('@/features/channels/components/dashboard/ChannelSearchDialog.vue'))
const route = useRoute()
const dialogStore = useDialogStore()

const canScrollToTop = ref(false)
const searchOpen = ref(false)
const isClientRoute = computed(() => ['opencode', 'claude-code', 'gpt', 'pi-agent', 'dsh', 'antigravity'].includes(String(route.name ?? '')))

function updateScrollPosition() {
  canScrollToTop.value = window.scrollY > 360
}

function scrollToTop() {
  const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  window.scrollTo({ top: 0, behavior: reduceMotion ? 'instant' : 'smooth' })
}

function handleGlobalShortcut(event: KeyboardEvent) {
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault()
    searchOpen.value = !searchOpen.value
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

<style scoped>
@reference "@/styles/index.css";

.back-to-top {
  @apply fixed z-20 grid size-9 place-items-center rounded-full border border-border bg-popover/90 text-muted-foreground shadow-card transition-colors;
  right: max(1rem, env(safe-area-inset-right));
  bottom: calc(max(1rem, env(safe-area-inset-bottom)) + var(--quick-actions-offset, 0px));
  backdrop-filter: blur(8px);
}
.back-to-top:hover {
  @apply border-primary/45 text-primary bg-popover;
}
.above-sticky-actions { --quick-actions-offset: 4.5rem; }
.back-top-fade-enter-active, .back-top-fade-leave-active { transition: opacity 160ms ease, transform 160ms ease; }
.back-top-fade-enter-from, .back-top-fade-leave-to { opacity: 0; transform: translateY(8px); }
</style>
