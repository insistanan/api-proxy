<template>
  <nav
    class="app-navigation"
    aria-label="主导航"
    @keydown.left.prevent="switchGroup(-1)"
    @keydown.right.prevent="switchGroup(1)"
  >
    <NavigationGroupMenu v-for="group in navigationGroups" :key="group.key" :group="group" @navigate="handleNavClick" />
  </nav>
</template>

<script setup lang="ts">
import { watch } from 'vue'
import { useRoute } from 'vue-router'
import { closeAllMenus } from '@/shared/ui/overlay/context'
import NavigationGroupMenu from '@/app/layout/NavigationGroupMenu.vue'
import { navigationGroups } from '@/router/navigation'
import { scrollKeyForRoute, scrollToTopSmooth } from '@/router/scrollMemory'

const route = useRoute()
function switchGroup(step: number) {
  const groups = Array.from(document.querySelectorAll<HTMLElement>('.app-navigation [data-hover-trigger]'))
  const index = groups.indexOf(document.activeElement as HTMLElement)
  groups[(index + step + groups.length) % groups.length]?.focus()
}
function handleNavClick(to: string) {
  if (route.path === to) scrollToTopSmooth(scrollKeyForRoute(route))
}
watch(
  () => route.path,
  () => closeAllMenus()
)
</script>

<style scoped>
.app-navigation {
  display: flex;
  flex: 1;
  min-width: 0;
  align-items: center;
  gap: 6px;
  padding-block: 6px;
}
</style>
