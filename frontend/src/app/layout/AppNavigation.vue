<template>
  <nav class="app-navigation" aria-label="主导航">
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
function handleNavClick(to: string) {
  if (route.path === to) scrollToTopSmooth(scrollKeyForRoute(route))
}
watch(() => route.path, () => closeAllMenus())
</script>

<style scoped>
.app-navigation { display: flex; flex: 1; align-items: center; gap: 6px; padding-block: 6px; }
</style>
