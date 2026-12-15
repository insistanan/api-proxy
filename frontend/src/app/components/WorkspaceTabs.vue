<template>
  <div
    role="tablist"
    :aria-label="label"
    class="flex max-w-full flex-wrap items-center gap-1 rounded-control border border-border bg-card p-1"
    @keydown="navigate"
  >
    <button
      v-for="item in items"
      :id="`${id}-${item.value}-tab`"
      :key="item.value"
      type="button"
      role="tab"
      :aria-selected="modelValue === item.value"
      :aria-controls="`${id}-panel`"
      :tabindex="modelValue === item.value ? 0 : -1"
      class="inline-flex min-h-10 items-center justify-center gap-2 rounded-control border px-3 py-2 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      :class="
        modelValue === item.value
          ? 'border-primary/25 bg-primary/10 text-primary shadow-sm'
          : 'border-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
      "
      @click="$emit('update:modelValue', item.value)"
    >
      {{ item.title
      }}<span
        v-if="item.count !== undefined"
        class="min-w-5 rounded-full bg-muted px-1.5 py-0.5 text-center text-xs tabular-nums"
        :class="item.count ? 'text-primary' : 'text-muted-foreground'"
        >{{ item.count }}</span
      >
    </button>
  </div>
</template>
<script setup lang="ts">
const props = defineProps<{
  id: string
  label: string
  modelValue: string
  items: Array<{ value: string; title: string; count?: number }>
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
function navigate(event: KeyboardEvent) {
  if (event.isComposing || event.defaultPrevented || !['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key))
    return
  const index = props.items.findIndex(item => item.value === props.modelValue)
  const target =
    event.key === 'Home'
      ? 0
      : event.key === 'End'
        ? props.items.length - 1
        : (index + (event.key === 'ArrowRight' ? 1 : -1) + props.items.length) % props.items.length
  const item = props.items[target]
  if (!item) return
  event.preventDefault()
  emit('update:modelValue', item.value)
  const container = event.currentTarget as HTMLElement
  container.querySelectorAll<HTMLElement>('[role="tab"]')[target]?.focus({ preventScroll: true })
}
</script>
