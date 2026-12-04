<template>
  <div class="flex shrink-0 items-center gap-0.5">
    <Button
      variant="text"
      size="small"
      :icon="theme.isDark ? 'mdi-white-balance-sunny' : 'mdi-weather-night'"
      class="header-tool"
      data-header-hit
      :aria-label="theme.isDark ? '切换为亮色模式' : '切换为暗色模式'"
      :title="theme.isDark ? '切换为亮色模式' : '切换为暗色模式'"
      @click="toggleLightDark"
    />
    <Button
      variant="text"
      size="small"
      class="header-tool theme-trigger"
      :class="{ 'is-current': open }"
      data-header-hit
      :aria-expanded="open"
      :aria-label="`外观主题：${themeName}，${modeName}`"
      :title="`外观主题：${themeName} · ${modeName}`"
      prepend-icon="mdi-eye-dropper"
      @click="open = true"
    >
      <span class="theme-trigger-name">{{ themeName }}</span>
    </Button>
    <AppDialog v-model="open" title="外观主题" max-width="780"><ThemePanel /></AppDialog>
  </div>
</template>
<script setup lang="ts">
import { computed, ref } from 'vue'
import { THEME_OPTIONS, THEME_PRESETS, useTheme } from '@/shared/theme'
import Button from '@/shared/ui/button/Button.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ThemePanel from '@/shared/theme/components/ThemePanel.vue'

const theme = useTheme()
const open = ref(false)
const themeName = computed(() => THEME_PRESETS.find(preset => preset.id === theme.preset)?.name ?? THEME_OPTIONS.palette[theme.settings.palette])
const modeName = computed(() => theme.settings.mode === 'system' ? `跟随系统（当前${theme.isDark ? '暗色' : '亮色'}）` : theme.isDark ? '暗色' : '亮色')

function toggleLightDark() {
  theme.update({ mode: theme.isDark ? 'light' : 'dark' })
}
</script>

<style scoped>
.theme-trigger-name { white-space: nowrap; }
</style>
