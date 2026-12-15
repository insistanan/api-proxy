<template>
  <Transition name="dirty-bar-slide">
    <div v-if="dirty" class="client-dirty-save-bar" role="region" aria-label="未保存修改操作栏">
      <div class="client-dirty-save-bar__inner">
        <div class="flex flex-wrap items-center gap-2 break-all text-sm font-medium text-foreground">
          <UiBadge color="warning" size="x-small" variant="tonal">未保存</UiBadge>
          <span>{{ target }}</span>
        </div>
        <div class="flex items-center gap-2">
          <UiButton variant="outlined" size="small" :disabled="saving || discardDisabled" @click="$emit('discard')">
            放弃修改
          </UiButton>
          <UiButton
            color="primary"
            size="small"
            prepend-icon="mdi-content-save"
            :loading="saving"
            :disabled="disabled"
            @click="$emit('save')"
          >
            {{ saveLabel }}
          </UiButton>
        </div>
      </div>
    </div>
  </Transition>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'

withDefaults(
  defineProps<{
    dirty: boolean
    target: string
    discardDisabled?: boolean
    saving?: boolean
    disabled?: boolean
    saveLabel?: string
  }>(),
  {
    saving: false,
    disabled: false,
    saveLabel: '保存配置'
  }
)

defineEmits<{
  save: []
  discard: []
}>()
</script>

<style scoped>
@reference "@/styles/index.css";

.client-dirty-save-bar {
  @apply sticky bottom-3 z-20 mt-6;
}
.client-dirty-save-bar__inner {
  @apply flex flex-wrap items-center justify-between gap-3 rounded-card border border-warning/40 bg-popover/95 px-4 py-2.5 shadow-popover;
  backdrop-filter: blur(10px);
}
.dirty-bar-slide-enter-active,
.dirty-bar-slide-leave-active {
  transition:
    opacity 160ms ease,
    transform 160ms ease;
}
.dirty-bar-slide-enter-from,
.dirty-bar-slide-leave-to {
  opacity: 0;
  transform: translateY(10px);
}
</style>
