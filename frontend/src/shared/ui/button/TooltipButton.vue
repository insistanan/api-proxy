<template>
  <UiTooltip :text="text" :location="location" :open-delay="openDelay" :content-class="contentClass">
    <template #activator>
      <UiButton variant="text" size="small" :aria-label="text" v-bind="$attrs" :icon="iconSize ? true : icon">
        <UiIcon v-if="iconSize" :icon="icon" :size="iconSize" :color="iconColor" />
      </UiButton>
    </template>
  </UiTooltip>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'

defineOptions({ inheritAttrs: false })
defineProps<{
  text: string
  icon: string
  location?: string
  openDelay?: string | number
  contentClass?: string
  iconSize?: string | number
  iconColor?: string
}>()
</script>
