<template>
  <HoverSurface :label="`${group.label}菜单`" class="nav-group" overlap-trigger :data-nav-group="group.key" :panel-class="`nav-dropdown-panel nav-dropdown-panel--${group.key}`">
    <template #trigger="{ open, close, panelId }">
      <router-link
        :to="defaultItem.to" class="nav-link" :class="{ 'is-in-group': inGroup }" exact-active-class="is-active" data-hover-trigger
        :aria-expanded="open" :aria-controls="panelId" aria-haspopup="menu"
        :aria-current="defaultItem.to === route.path ? 'page' : undefined"
        @click="emit('navigate', defaultItem.to); close()"
      >
        <span class="header-hit-label">{{ defaultItem.label }}</span>
      </router-link>
    </template>
    <template #panel="{ close }">
      <div class="nav-dropdown-list" @keydown="navigateItems">
        <router-link :to="defaultItem.to" class="nav-link nav-dropdown-current" exact-active-class="is-active" role="menuitem" @click="emit('navigate', defaultItem.to); close()">
          {{ defaultItem.label }}
        </router-link>
        <router-link v-for="(item, index) in alternatives" :key="item.to" :to="item.to" class="nav-dropdown-item" exact-active-class="is-active" role="menuitem" :style="{ '--menu-index': index }" @click="emit('navigate', item.to); close()">
          <span>{{ item.label }}</span>
        </router-link>
      </div>
    </template>
  </HoverSurface>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import type { NavigationGroup } from '@/router/navigation'
import HoverSurface from '@/shared/components/overlay/HoverSurface.vue'

const props = defineProps<{ group: NavigationGroup }>()
const emit = defineEmits<{ navigate: [to: string] }>()
const route = useRoute()
const defaultItem = props.group.items.find(item => item.to === props.group.defaultTo)!
const alternatives = props.group.items.filter(item => item !== defaultItem)
// 当前页是组内非默认项时，触发器仍显示默认项，只用颜色提示所在分组。
const inGroup = computed(() => alternatives.some(item => item.to === route.path))

function navigateItems(event: KeyboardEvent) {
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
  event.preventDefault()
  const items = Array.from((event.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('[role="menuitem"]'))
  const current = items.indexOf(document.activeElement as HTMLElement)
  const index = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1
    : (current + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
  items[index]?.focus()
}
</script>

<style>
.nav-group, .nav-dropdown-panel { --nav-tone: var(--primary); }
.nav-group[data-nav-group='activity'], .nav-dropdown-panel--activity { --nav-tone: var(--info); }
.nav-group[data-nav-group='clients'], .nav-dropdown-panel--clients { --nav-tone: var(--warning); }
.nav-group[data-nav-group='extensions'], .nav-dropdown-panel--extensions { --nav-tone: var(--success); }
.nav-group {
  display: flex; flex-shrink: 0; align-items: center; width: 144px;
  border: 1px solid color-mix(in srgb, var(--nav-tone) 20%, var(--border)); border-radius: var(--radius-card);
  background: color-mix(in srgb, var(--nav-tone) 4%, var(--surface));
  transition: border-color 180ms ease, background-color 180ms ease;
}
.nav-group[data-nav-group='activity'] { width: 96px; }
.nav-group[data-nav-group='clients'] { width: 148px; }
.nav-group[data-nav-group='extensions'] { width: 136px; }
.nav-group.is-open { opacity: 0; }
.nav-link, .nav-dropdown-item {
  position: relative; display: flex; align-items: center; width: 100%; min-height: 38px;
  padding: 6px 15px; color: var(--muted-foreground); font-size: 13px; font-weight: 550;
  line-height: 24px; white-space: nowrap; text-decoration: none;
  transition: background-color 160ms ease, color 160ms ease;
}
.nav-link { border-radius: inherit; font-weight: 600; }
.nav-link:hover, .nav-dropdown-item:hover { color: var(--foreground); background: color-mix(in srgb, var(--nav-tone) 8%, transparent); }
.nav-link:focus-visible, .nav-dropdown-item:focus-visible { outline: 2px solid var(--nav-tone); outline-offset: -3px; }
.nav-link.is-in-group { color: var(--nav-tone); }
.nav-link.is-active, .nav-dropdown-item.is-active { color: var(--nav-tone); background: color-mix(in srgb, var(--nav-tone) 11%, transparent); font-weight: 700; }
.nav-link.is-active::before, .nav-dropdown-item.is-active::before {
  content: ''; position: absolute; left: 5px; top: 50%; width: 2px; height: 16px;
  border-radius: var(--radius-control); background: currentColor; transform: translateY(-50%);
}
.nav-dropdown-panel {
  width: var(--reka-popover-trigger-width); padding: 0; overflow-x: hidden; overflow-y: auto;
  border-radius: var(--radius-card);
  border-color: color-mix(in srgb, var(--nav-tone) 24%, var(--border));
}
.nav-dropdown-list { display: grid; }
.nav-dropdown-current { border-radius: 0; }
.nav-dropdown-item:hover, .nav-dropdown-item:focus-visible { color: var(--nav-tone); }
@media (prefers-reduced-motion: no-preference) {
  .nav-dropdown-panel[data-state='open'] { animation: nav-unfold 220ms cubic-bezier(.2, .75, .25, 1); }
  .nav-dropdown-panel[data-state='closed'] { animation: nav-fold 130ms ease-in; }
  .nav-dropdown-panel[data-state='open'] .nav-dropdown-item { animation: nav-menu-arrive 210ms ease-out backwards; animation-delay: calc(var(--menu-index) * 22ms + 40ms); }
}
@keyframes nav-unfold {
  from { opacity: 0; transform: translateY(-4px); }
  to { opacity: 1; transform: translateY(0); }
}
@keyframes nav-fold { to { opacity: 0; transform: translateY(-2px); } }
@keyframes nav-menu-arrive { from { opacity: 0; transform: translateY(-4px); } to { opacity: 1; transform: none; } }
@media (prefers-reduced-motion: reduce) { .nav-link, .nav-dropdown-item, .nav-group { transition: none; } }
</style>
