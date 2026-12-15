<template>
  <header :class="compact ? 'mb-3 flex flex-wrap items-center justify-between gap-2' : 'page-header'">
    <p v-if="compact && description" class="m-0 text-xs text-muted-foreground">{{ description }}</p>
    <div v-if="!compact" class="page-header__copy">
      <h1>{{ title }}</h1>
      <p v-if="description" class="page-header__description">{{ description }}</p>
    </div>
    <div v-if="$slots.default" :class="compact ? 'flex flex-wrap items-center gap-2' : 'page-header__actions'">
      <slot></slot>
    </div>
  </header>
</template>

<script setup lang="ts">
defineProps<{ title: string; description?: string; compact?: boolean }>()
</script>

<style scoped>
@reference "@/styles/index.css";

.page-header {
  @apply flex flex-wrap items-start justify-between gap-3 mb-(--space-section) min-w-0 py-0.5;
}
.page-header__copy {
  @apply min-w-0;
}
h1 {
  @apply m-0 text-foreground text-(length:--type-heading) leading-tight font-semibold;
}
.page-header__description {
  @apply mt-1.5 max-w-[72ch] text-muted-foreground text-[13px] leading-6;
}
.page-header__actions {
  @apply flex shrink-0 items-center flex-wrap justify-end gap-2 max-w-full;
}
@media (max-width: 700px) {
  .page-header {
    @apply items-start flex-col gap-3 mb-4;
  }
  .page-header__actions {
    @apply justify-start w-full;
  }
  h1 {
    @apply [font-size:1.375rem];
  }
}
</style>
