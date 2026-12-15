<template>
  <HoverSurface align="end" label="外观主题设置" role="dialog" panel-class="theme-popover">
    <template #trigger="{ open, show, panelId }">
      <Button
        variant="text"
        size="small"
        class="header-tool theme-trigger"
        data-header-hit
        data-hover-trigger
        prepend-icon="mdi-theme-light-dark"
        :aria-label="`外观主题：${themeName}，${modeName}。打开外观设置`"
        :aria-expanded="open"
        :aria-controls="panelId"
        aria-haspopup="dialog"
        @click="show"
      >
        <time class="theme-clock" :datetime="clockDateTime">{{ clockText }}</time>
      </Button>
    </template>

    <template #panel>
      <div>
        <div class="theme-popover__heading">
          <div>
            <span class="theme-popover__eyebrow">当前主题</span>
            <strong>{{ themeName }}</strong>
          </div>
          <span class="theme-popover__mode">{{ modeName }}</span>
        </div>
        <ThemePanel />
      </div>
    </template>
  </HoverSurface>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { THEME_OPTIONS, THEME_PRESETS, useTheme } from '@/shared/theme'
import Button from '@/shared/ui/button/Button.vue'
import HoverSurface from '@/shared/components/overlay/HoverSurface.vue'
import ThemePanel from '@/shared/theme/components/ThemePanel.vue'
import { formatClockTime } from '@/shared/utils/datetime'

const theme = useTheme()
const now = ref(Date.now())
const clockText = computed(() => formatClockTime(now.value, undefined, true))
const clockDateTime = computed(() => new Date(now.value).toISOString())
const themeName = computed(
  () => THEME_PRESETS.find(preset => preset.id === theme.preset)?.name ?? THEME_OPTIONS.palette[theme.settings.palette]
)
const modeName = computed(() =>
  theme.settings.mode === 'system'
    ? `跟随系统 · 当前${theme.isDark ? '暗色' : '亮色'}`
    : theme.isDark
      ? '暗色模式'
      : '亮色模式'
)

let clockTimer: ReturnType<typeof setInterval> | undefined

onMounted(() => {
  clockTimer = setInterval(() => {
    now.value = Date.now()
  }, 1000)
})

onUnmounted(() => {
  if (clockTimer !== undefined) clearInterval(clockTimer)
})
</script>

<style>
.theme-trigger {
  gap: 7px !important;
  padding-inline: 9px !important;
}
.theme-clock {
  font-variant-numeric: tabular-nums;
  font-size: 12px;
  letter-spacing: 0.025em;
  white-space: nowrap;
}
.theme-popover {
  width: 540px;
  max-height: min(760px, var(--reka-popover-content-available-height));
  padding: 15px;
  overscroll-behavior: contain;
}
.theme-popover__heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  border-bottom: 1px solid color-mix(in srgb, var(--primary) 18%, var(--border));
  padding: 1px 1px 13px;
  margin-bottom: 15px;
}
.theme-popover__heading > div {
  display: grid;
  gap: 2px;
}
.theme-popover__eyebrow {
  color: var(--muted-foreground);
  font-size: 11px;
}
.theme-popover__heading strong {
  font-size: 15px;
  font-weight: 700;
}
.theme-popover__mode {
  border: 1px solid color-mix(in srgb, var(--primary) 22%, var(--border));
  border-radius: var(--radius-badge);
  background: color-mix(in srgb, var(--primary) 8%, var(--surface));
  padding: 4px 9px;
  color: var(--primary);
  font-size: 11px;
  white-space: nowrap;
}
</style>
