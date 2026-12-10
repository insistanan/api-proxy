<template>
  <div class="settings-actions">
    <UiButton :type="type" color="primary" prepend-icon="mdi-content-save" :loading="loading" :disabled="disabled" @click="emit('click', $event)">
      <slot ></slot>
    </UiButton>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'

defineProps<{ type?: 'button' | 'submit'; loading: boolean; disabled: boolean }>()
const emit = defineEmits<{ click: [event: MouseEvent] }>()
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
