<template>
  <section class="space-y-5" aria-label="外观设置">
    <UiAlert v-if="theme.error" type="error">
      {{ theme.error }}
    </UiAlert>

    <!-- 顶置明暗模式分段控件 -->
    <div
      class="flex flex-wrap items-center justify-between gap-3 rounded-card border border-border/80 bg-(--control-muted-surface) px-3.5 py-2.5"
    >
      <div>
        <h3 class="text-sm font-semibold">明暗模式</h3>
        <p class="mt-0.5 text-xs text-muted-foreground">外观更改立即生效，保存在当前浏览器。</p>
      </div>
      <UiToggleGroup
        :model-value="theme.settings.mode"
        aria-label="明暗模式"
        @update:model-value="v => v && theme.update({ mode: v as ThemeMode })"
      >
        <UiButton value="light" size="small" prepend-icon="mdi-white-balance-sunny">亮色</UiButton>
        <UiButton value="dark" size="small" prepend-icon="mdi-weather-night">暗色</UiButton>
        <UiButton value="system" size="small">跟随系统</UiButton>
      </UiToggleGroup>
    </div>

    <!-- 9 套一键主题 3 列排布 -->
    <div>
      <div class="mb-2.5 flex items-center justify-between gap-2">
        <h3 class="text-sm font-semibold">
          主题预设
          <span class="font-normal text-muted-foreground" role="status"
            >·
            {{
              theme.preset === 'custom' ? '自定义' : THEME_PRESETS.find(item => item.id === theme.preset)?.name
            }}</span
          >
        </h3>
        <span class="text-xs text-muted-foreground">{{ THEME_PRESETS.length }} 套</span>
      </div>
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3">
        <button
          v-for="preset in THEME_PRESETS"
          :key="preset.id"
          type="button"
          class="group overflow-hidden rounded-card border bg-popover text-left transition-[border-color,box-shadow] hover:border-primary"
          :class="theme.preset === preset.id ? 'border-primary ring-2 ring-ring/25' : 'border-border'"
          :aria-pressed="theme.preset === preset.id"
          @click="theme.applyPreset(preset.id)"
        >
          <div
            :data-palette="preset.settings.palette"
            :data-theme-mode="theme.isDark ? 'dark' : 'light'"
            :data-radius="preset.settings.radius"
            :data-surface="preset.settings.surface"
            :data-decoration="preset.settings.decoration"
            :data-opacity="preset.settings.opacity"
            class="theme-preview relative isolate h-24 overflow-hidden bg-background p-2.5 text-foreground"
          >
            <span
              v-if="preset.settings.decoration !== 'plain' && preset.settings.decoration !== 'arabesque'"
              :data-texture="preset.settings.surface === 'glass' ? 'glass' : preset.settings.palette"
              aria-hidden="true"
              class="theme-texture pointer-events-none absolute inset-0 -z-10"
            ></span>
            <ArabesquePattern
              v-if="preset.settings.decoration === 'arabesque'"
              class="pointer-events-none absolute inset-0 -z-10 size-full"
            />
            <span
              v-else-if="preset.settings.decoration !== 'none' && preset.settings.decoration !== 'plain'"
              class="pointer-events-none absolute inset-0 -z-10 bg-primary/18"
              :class="
                preset.settings.decoration === 'waves'
                  ? 'translate-y-12 -rotate-12 rounded-[50%]'
                  : preset.settings.decoration === 'confetti'
                    ? 'translate-x-12 -translate-y-12 rotate-12 rounded-full bg-accent/35'
                    : 'blur-lg'
              "
            ></span>
            <div class="panel-surface flex h-full flex-col gap-1.5 p-2">
              <span class="flex items-center gap-1.5 border-b border-border/60 pb-1.5"
                ><span class="size-2 rounded-full bg-primary"></span
                ><span class="h-1.5 w-10 rounded-full bg-foreground/25"></span
                ><span class="ml-auto h-3 w-6 rounded-badge bg-primary"></span
              ></span>
              <span class="flex min-h-0 flex-1 gap-1.5" aria-hidden="true"
                ><span class="w-5 rounded-control bg-muted"></span
                ><span class="flex min-w-0 flex-1 flex-col gap-1"
                  ><span class="h-1.5 w-3/4 rounded-full bg-primary/25"></span
                  ><span class="theme-preview-meter h-1.5 w-full overflow-hidden rounded-full bg-muted"
                    ><span class="block h-full w-2/3 bg-success"></span></span
                  ><span class="theme-preview-activity flex min-h-2 flex-1 items-end gap-0.5"
                    ><span
                      v-for="(height, index) in [40, 70, 50, 100, 65, 85, 55]"
                      :key="index"
                      class="w-1 bg-primary/45"
                      :style="{ height: `${height}%` }"
                    ></span></span></span
              ></span>
            </div>
          </div>
          <span class="flex items-center justify-between gap-2 px-3 pt-2 pb-0.5 text-sm font-semibold">
            <span>{{ preset.name }}</span>
            <UiIcon v-if="theme.preset === preset.id" icon="mdi-check-circle" :size="15" class="text-primary" />
          </span>
          <span v-if="preset.description" class="block px-3 pb-2.5 text-[11px] leading-4 text-muted-foreground">{{
            preset.description
          }}</span>
        </button>
      </div>
    </div>

    <!-- 细粒度自定义控件 -->
    <div class="space-y-4 border-t border-border/60 pt-4">
      <h3 class="text-sm font-semibold">自定义微调</h3>

      <!-- 主题色色卡直选 -->
      <div class="space-y-2">
        <span class="block text-xs font-medium text-muted-foreground">主题色</span>
        <div class="flex flex-wrap gap-2" role="group" aria-label="主题色">
          <button
            v-for="(name, key) in THEME_OPTIONS.palette"
            :key="key"
            type="button"
            class="inline-flex items-center gap-2 rounded-control border px-2.5 py-1.5 text-xs font-medium transition-[border-color,background-color,box-shadow]"
            :class="
              theme.settings.palette === key
                ? 'border-primary bg-primary/12 text-primary ring-1 ring-primary/30'
                : 'border-border bg-(--control-surface) text-foreground hover:border-outline'
            "
            :aria-pressed="theme.settings.palette === key"
            @click="theme.update({ palette: key as ThemePalette })"
          >
            <span class="inline-flex items-center -space-x-1" aria-hidden="true">
              <span
                class="size-3.5 rounded-full border border-white/60 shadow-xs"
                :style="{ backgroundColor: PALETTE_SWATCHES[key as ThemePalette].primary }"
              ></span>
              <span
                class="size-2.5 rounded-full border border-white/60"
                :style="{ backgroundColor: PALETTE_SWATCHES[key as ThemePalette].accent }"
              ></span>
            </span>
            <span>{{ name }}</span>
          </button>
        </div>
      </div>

      <!-- 卡片质感 + 圆角 + 通透度 -->
      <div class="grid gap-4 md:grid-cols-2">
        <div class="space-y-2">
          <span class="block text-xs font-medium text-muted-foreground">卡片质感</span>
          <div class="flex flex-wrap gap-1.5" role="group" aria-label="卡片质感">
            <UiButton
              v-for="(name, key) in THEME_OPTIONS.surface"
              :key="key"
              size="x-small"
              :variant="theme.settings.surface === key ? 'solid' : 'outlined'"
              :color="theme.settings.surface === key ? 'primary' : undefined"
              :aria-pressed="theme.settings.surface === key"
              @click="theme.update({ surface: key as ThemeSurface })"
            >
              {{ name }}
            </UiButton>
          </div>
        </div>

        <div class="space-y-2">
          <span class="block text-xs font-medium text-muted-foreground">圆角风格</span>
          <UiToggleGroup
            :model-value="theme.settings.radius"
            aria-label="圆角风格"
            @update:model-value="v => v && theme.update({ radius: v as ThemeRadius })"
          >
            <UiButton v-for="(name, key) in THEME_OPTIONS.radius" :key="key" :value="key" size="x-small">{{
              name
            }}</UiButton>
          </UiToggleGroup>
        </div>
      </div>

      <!-- 全主题通用表面通透度（对所有 6 种材质生效） -->
      <div class="space-y-2">
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <span class="text-xs font-medium text-muted-foreground">表面通透度</span>
          <span class="text-[11px] text-muted-foreground"
            >全主题联动卡片、分组、按钮、输入框、顶栏与弹层，并内置可读性下限</span
          >
        </div>
        <UiToggleGroup
          :model-value="theme.settings.opacity"
          aria-label="表面通透度"
          @update:model-value="v => v != null && theme.update({ opacity: Number(v) as ThemeOpacity })"
        >
          <UiButton v-for="(name, key) in THEME_OPTIONS.opacity" :key="key" :value="Number(key)" size="x-small">{{
            name
          }}</UiButton>
        </UiToggleGroup>
      </div>

      <!-- 背景装饰 -->
      <div class="space-y-2">
        <span class="block text-xs font-medium text-muted-foreground">背景装饰</span>
        <div class="flex flex-wrap gap-1.5" role="group" aria-label="背景装饰">
          <UiButton
            v-for="(name, key) in THEME_OPTIONS.decoration"
            :key="key"
            size="x-small"
            :variant="theme.settings.decoration === key ? 'solid' : 'outlined'"
            :color="theme.settings.decoration === key ? 'primary' : undefined"
            :aria-pressed="theme.settings.decoration === key"
            @click="theme.update({ decoration: key as ThemeDecoration })"
          >
            {{ name }}
          </UiButton>
        </div>
      </div>
    </div>

    <div class="flex flex-wrap items-center justify-between gap-3 border-t border-border/60 pt-4">
      <div class="flex items-center gap-4">
        <h3 class="text-sm font-semibold">界面音效</h3>
        <UiSwitch v-model="preferences.headerSoundEnabled" label="播放交互音效" />
      </div>
      <UiButton variant="outlined" size="small" prepend-icon="mdi-backup-restore" @click="theme.reset()">
        恢复默认外观
      </UiButton>
    </div>
    <p class="text-xs leading-5 text-muted-foreground">
      所有外观与通透度参数即时应用并保存在当前浏览器；鎏金文书在调低通透度时保留温润羊皮纸可读下限。
    </p>
  </section>
</template>
<script setup lang="ts">
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import ArabesquePattern from '@/shared/theme/components/ArabesquePattern.vue'
import { PALETTE_SWATCHES } from '@/shared/theme/catalog'
import {
  THEME_OPTIONS,
  THEME_PRESETS,
  useTheme,
  type ThemeDecoration,
  type ThemeMode,
  type ThemeOpacity,
  type ThemePalette,
  type ThemeRadius,
  type ThemeSurface
} from '@/shared/theme'
import { usePreferencesStore } from '@/shared/stores/preferences'

const theme = useTheme()
const preferences = usePreferencesStore()
</script>

<style scoped>
.theme-preview[data-palette='pop'] .theme-preview-meter > span {
  background-image: repeating-linear-gradient(-55deg, transparent 0 4px, #fff7 4px 6px);
}
.theme-preview[data-palette='pop'] .theme-preview-activity > span {
  border-radius: 3px 3px 0 0;
  background: var(--primary);
}
.theme-preview[data-palette='breeze'] .theme-preview-activity > span,
.theme-preview[data-palette='ocean'] .theme-preview-activity > span {
  border-radius: 3px;
}
.theme-preview[data-radius='square'] .theme-preview-activity > span {
  border-radius: 0;
}
.theme-preview .panel-surface {
  background-image: none;
  border-color: var(--border);
}
.theme-preview[data-surface='antique'] .panel-surface {
  border-color: var(--border);
  background: var(--card);
  box-shadow:
    inset 0 2px var(--antique-band),
    var(--shadow-card);
}
.theme-preview[data-surface='antique'] .panel-surface > span:first-child {
  border-color: var(--border);
}
</style>
