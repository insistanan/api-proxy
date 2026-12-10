<template>
  <UiDialog ref="dialog" overlay><slot></slot></UiDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'

const dialog = ref<InstanceType<typeof UiDialog>>()
defineExpose({ contentEl: computed(() => dialog.value?.contentEl) })
</script>
