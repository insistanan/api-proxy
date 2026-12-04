<template>
  <div v-if="compact" class="mobile-nav">
    <button
      type="button"
      class="mobile-nav-trigger"
      data-header-hit
      :aria-expanded="drawerOpen"
      aria-label="打开主导航菜单"
      @click="drawerOpen = true"
    >
      <UiIcon size="18">mdi-menu</UiIcon>
      <span class="mobile-nav-trigger__label">{{ currentLabel }}</span>
      <UiIcon size="16" class="opacity-70">mdi-chevron-down</UiIcon>
    </button>

    <UiDialog v-model="drawerOpen" drawer custom-title title="页面导航" class="mobile-nav-drawer">
      <aside class="flex h-full min-h-0 flex-col">
        <header class="flex shrink-0 items-center justify-between gap-3 border-b border-border px-4 py-3.5">
          <div>
            <DialogTitle as="h2" class="text-base font-semibold">页面导航</DialogTitle>
            <p class="mt-0.5 text-xs text-muted-foreground">按功能模块快速跳转</p>
          </div>
          <UiButton icon="mdi-close" variant="text" size="small" aria-label="关闭导航菜单" @click="drawerOpen = false" />
        </header>
        <div class="flex-1 overflow-y-auto px-3 py-3 space-y-4">
          <section v-for="group in navigationGroups" :key="group.key" class="mobile-nav-group" :data-nav-group="group.key">
            <h3 class="mobile-nav-group__title">{{ group.label }}</h3>
            <div class="mobile-nav-group__grid">
              <router-link
                v-for="item in group.items"
                :key="item.to"
                :to="item.to"
                class="mobile-nav-item"
                active-class="is-active"
                @click="handleNavClick(item.to, true)"
              >
                <span>{{ item.label }}</span>
              </router-link>
            </div>
          </section>
        </div>
      </aside>
    </UiDialog>
  </div>

  <nav v-else ref="navElement" class="app-navigation" aria-label="主导航">
    <button v-if="overflowing" type="button" class="nav-scroll" data-header-hit :disabled="atStart" aria-label="查看前面的导航入口" @click="scrollNavigation(-1)">
      <UiIcon size="20">mdi-chevron-left</UiIcon>
    </button>
    <div ref="viewport" class="nav-viewport" @scroll.passive="updateScrollPosition">
      <div ref="track" class="nav-track">
        <div v-for="group in navigationGroups" :key="group.key" class="nav-group" :data-nav-group="group.key" role="group" :aria-label="group.label">
          <router-link
            v-for="item in group.items"
            :key="item.to"
            :to="item.to"
            class="nav-link"
            data-header-hit
            active-class="is-active"
            @click="handleNavClick(item.to, false)"
          >
            <span class="header-hit-label">{{ item.label }}</span>
          </router-link>
        </div>
      </div>
    </div>
    <button v-if="overflowing" type="button" class="nav-scroll" data-header-hit :disabled="atEnd" aria-label="查看后面的导航入口" @click="scrollNavigation(1)">
      <UiIcon size="20">mdi-chevron-right</UiIcon>
    </button>
  </nav>
</template>

<script setup lang="ts">
import { DialogTitle } from 'reka-ui'
import UiButton from '@/shared/ui/button/Button.vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { navigationGroups } from '@/router/navigation'
import { scrollKeyForRoute, scrollToTopSmooth } from '@/router/scrollMemory'

const props = defineProps<{ compact?: boolean }>()

const route = useRoute()
const drawerOpen = ref(false)
const navElement = ref<HTMLElement>()
const viewport = ref<HTMLElement>()
const track = ref<HTMLElement>()
const overflowing = ref(false)
const atStart = ref(true)
const atEnd = ref(true)
let resizeObserver: ResizeObserver | undefined

const currentLabel = computed(() => {
  for (const group of navigationGroups) {
    const found = group.items.find(item => route.path === item.to || route.path.startsWith(`${item.to}/`))
    if (found) return found.label
  }
  if (route.path === '/settings') return '设置'
  return '导航'
})

function handleNavClick(to: string, fromDrawer: boolean) {
  if (fromDrawer) drawerOpen.value = false
  if (route.path === to) {
    scrollToTopSmooth(scrollKeyForRoute(route))
  }
}

function updateScrollPosition() {
  const element = viewport.value
  if (!element) return
  atStart.value = element.scrollLeft <= 1
  atEnd.value = element.scrollLeft + element.clientWidth >= element.scrollWidth - 1
}

function scrollNavigation(direction: number) {
  const element = viewport.value
  if (element) element.scrollBy({ left: direction * element.clientWidth * 0.8, behavior: 'instant' })
}

// 只滚动导航容器，切换页面或前进后退时不牵动正文的滚动位置。
async function revealActiveLink() {
  if (props.compact) return
  await nextTick()
  const element = viewport.value
  const active = track.value?.querySelector<HTMLElement>('.is-active')
  if (!element || !active) return
  const bounds = element.getBoundingClientRect()
  const link = active.getBoundingClientRect()
  const offset = link.left < bounds.left ? link.left - bounds.left : Math.max(0, link.right - bounds.right)
  element.scrollBy({ left: offset, behavior: 'instant' })
  updateScrollPosition()
}

function bindObserver() {
  resizeObserver?.disconnect()
  if (props.compact || !navElement.value || !track.value) {
    overflowing.value = false
    return
  }
  resizeObserver = new ResizeObserver(() => {
    if (!navElement.value || !track.value) return
    // 按整个导航的宽度判断，避免箭头自身占位导致溢出状态反复切换。
    overflowing.value = track.value.scrollWidth > navElement.value.clientWidth + 1
    void revealActiveLink()
  })
  for (const element of [navElement.value, viewport.value, track.value]) {
    if (element) resizeObserver.observe(element)
  }
}

watch(() => route.path, () => {
  drawerOpen.value = false
  void revealActiveLink()
})
watch(() => props.compact, async compact => {
  if (!compact) drawerOpen.value = false
  await nextTick()
  bindObserver()
})

onMounted(() => {
  bindObserver()
  void revealActiveLink()
})
onUnmounted(() => resizeObserver?.disconnect())
</script>

<style scoped>
@reference "@/styles/index.css";

.app-navigation { @apply flex items-center [flex:1_1_auto] min-w-0 gap-1; }
.nav-viewport { @apply [flex:1] min-w-0 overflow-x-auto [overscroll-behavior-x:contain] [scrollbar-width:none]; }
.nav-viewport::-webkit-scrollbar { @apply hidden; }
.nav-track { @apply flex items-center gap-1 [width:max-content] [padding:6px_4px]; }
.nav-group {
  --nav-tone: var(--primary);
  --nav-tone-foreground: var(--primary-foreground);
  @apply relative flex shrink-0 items-center gap-0 rounded-card border p-0.5;
  border-color: color-mix(in srgb, var(--nav-tone) 16%, transparent);
  background: color-mix(in srgb, var(--nav-tone) 5%, var(--surface));
  box-shadow: inset 0 1px 0 color-mix(in srgb, var(--surface-bright) 45%, transparent);
}
.nav-group[data-nav-group='activity'],
.mobile-nav-group[data-nav-group='activity'] { --nav-tone: var(--info); --nav-tone-foreground: var(--info-foreground); }
.nav-group[data-nav-group='clients'],
.mobile-nav-group[data-nav-group='clients'] { --nav-tone: var(--warning); --nav-tone-foreground: var(--warning-foreground); }
.nav-group[data-nav-group='extensions'],
.mobile-nav-group[data-nav-group='extensions'] { --nav-tone: var(--success); --nav-tone-foreground: var(--success-foreground); }
.nav-link { @apply relative isolate flex min-h-8.5 items-center overflow-hidden rounded-control [padding:4px_7px] text-[13px] font-medium leading-6 whitespace-nowrap no-underline; color: var(--muted-foreground); }
.nav-link::before { content: ''; position: absolute; inset: 0; z-index: -1; pointer-events: none; opacity: 0; background: linear-gradient(110deg, transparent 15%, color-mix(in srgb, var(--surface-bright) 25%, transparent) 50%, transparent 85%); transform: translateX(-100%); }
.nav-link:hover, .nav-link:focus-visible { color: var(--foreground); background: color-mix(in srgb, var(--nav-tone) 12%, transparent); }
.nav-link.is-active { color: var(--nav-tone-foreground); background: var(--nav-tone); font-weight: 750; box-shadow: inset 0 1px 0 #fff3, 0 2px 6px color-mix(in srgb, var(--nav-tone) 25%, transparent); }
.nav-link.is-active::after { content: ''; position: absolute; bottom: 3px; left: calc(50% - 7px); width: 14px; height: 2px; border-radius: 2px; background: currentColor; opacity: .7; }
.header-hit-label { display: inline-block; }

.mobile-nav { @apply flex items-center min-w-0; }
.mobile-nav-trigger {
  @apply inline-flex min-h-9 max-w-44 items-center gap-1.5 rounded-control border px-2.5 py-1.5 text-[13px] font-medium text-foreground transition-colors;
  border-color: color-mix(in srgb, var(--primary) 24%, var(--border));
  background: color-mix(in srgb, var(--primary) 8%, var(--surface));
}
.mobile-nav-trigger:hover { background: color-mix(in srgb, var(--primary) 14%, var(--surface)); }
.mobile-nav-trigger__label { @apply truncate; }
.mobile-nav-group {
  --nav-tone: var(--primary);
  --nav-tone-foreground: var(--primary-foreground);
  @apply rounded-card border border-border/80 p-3;
  background: color-mix(in srgb, var(--nav-tone) 4%, var(--surface));
}
.mobile-nav-group__title {
  @apply mb-2.5 text-xs font-semibold tracking-wide;
  color: var(--nav-tone);
}
.mobile-nav-group__grid {
  @apply grid grid-cols-2 gap-1.5;
}
.mobile-nav-item {
  @apply flex min-h-10 items-center rounded-control border border-transparent px-3 py-2 text-[13px] font-medium text-foreground no-underline transition-colors;
  background: color-mix(in srgb, var(--surface) 75%, transparent);
}
.mobile-nav-item:hover {
  border-color: color-mix(in srgb, var(--nav-tone) 28%, var(--border));
  background: color-mix(in srgb, var(--nav-tone) 10%, var(--surface));
}
.mobile-nav-item.is-active {
  color: var(--nav-tone-foreground);
  background: var(--nav-tone);
  font-weight: 700;
}

[data-palette='pop'] .nav-group { border-width: 1.5px; border-color: color-mix(in srgb, var(--nav-tone) 28%, transparent); box-shadow: 2px 2px 0 color-mix(in srgb, var(--accent) 25%, transparent); }
[data-palette='pop'] .nav-link.is-active { box-shadow: 2px 2px 0 var(--accent); }
[data-palette='breeze'] .nav-group { background: color-mix(in srgb, var(--nav-tone) 3%, var(--surface)); }
[data-radius='square'] .nav-group { border-bottom-width: 2px; }
@media (prefers-reduced-motion: no-preference) and (hover: hover) {
  .nav-link[data-pointer-active='true']::before { opacity: .8; animation: nav-glint 600ms var(--ease-out) 1; }
  .nav-link[data-hover-speed='swift']::before { animation-duration: 300ms; }
  .nav-link[data-hover-speed='slow']::before { animation-duration: 850ms; }
}
@keyframes nav-glint { to { transform: translateX(100%); } }
.nav-scroll { @apply grid [place-items:center] shrink-0 w-8 h-9 rounded-control text-foreground [background:color-mix(in_srgb,_var(--foreground)_5%,_transparent)]; }
.nav-scroll:hover:not(:disabled) { @apply text-primary [background:color-mix(in_srgb,_var(--primary)_10%,_transparent)]; }
.nav-scroll:disabled { @apply opacity-30 cursor-default; }
.nav-scroll:focus-visible { @apply [outline-offset:-3px]; }
@media (pointer: coarse) { .nav-link { @apply min-h-11 px-3; } .nav-scroll { @apply w-11 h-11; } .nav-track { @apply py-0.5; } }
</style>
