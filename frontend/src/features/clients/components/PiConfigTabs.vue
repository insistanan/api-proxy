<template>
  <nav class="pi-config-tabs" aria-label="Pi 客户端配置">
    <RouterLink to="/pi-agent" class="pi-config-tab">Pi</RouterLink>
    <RouterLink to="/pi-roam" class="pi-config-tab">Pi Roam</RouterLink>
  </nav>
</template>

<script setup lang="ts">
import { RouterLink } from 'vue-router'
</script>

<style scoped>
.pi-config-tabs {
  display: flex;
  width: fit-content;
  gap: 4px;
  padding: 4px;
  margin-bottom: 16px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: color-mix(in srgb, var(--surface-variant) 45%, transparent);
}
.pi-config-tab {
  display: inline-flex;
  align-items: center;
  min-height: 36px;
  padding: 0 14px;
  border-radius: var(--radius-control);
  color: var(--muted-foreground);
  font-size: 13px;
  font-weight: 550;
  text-decoration: none;
  transition:
    background-color 160ms ease,
    color 160ms ease;
}
.pi-config-tab:hover {
  color: var(--foreground);
  background: color-mix(in srgb, var(--primary) 8%, transparent);
}
.pi-config-tab.router-link-active {
  color: var(--primary);
  background: color-mix(in srgb, var(--primary) 11%, transparent);
  font-weight: 700;
}
</style>
