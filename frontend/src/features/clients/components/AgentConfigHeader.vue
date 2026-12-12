<template>
  <div class="agent-config-header">
    <PageHeader :title="title" :description="description">
      <slot></slot>
    </PageHeader>
  </div>
</template>

<script setup lang="ts">
import PageHeader from '@/shared/components/layout/PageHeader.vue'

defineProps<{
  title: string
  description?: string
}>()
</script>

<style src="@/features/clients/styles/agent-config.css"></style>
