<template>
  <component
    :is="to ? RouterLink : href ? 'a' : 'button'"
    v-bind="to ? { to } : href ? { href } : { type: type ?? 'button', disabled: blocked }"
    :class="
      cn(
        buttonVariants({ size: normalizedSize }),
        icon ? 'aspect-square px-0' : '',
        loading && !icon && !prependIcon && 'relative',
        block && 'w-full',
        appearance,
        rounding,
        $attrs.class as string
      )
    "
    :aria-disabled="blocked || undefined"
    :data-loading-text="(loading && !icon && !prependIcon) || undefined"
    :style="heightStyle"
    :data-color="color"
    :data-variant="variant || 'solid'"
    :aria-busy="loading || undefined"
    :aria-pressed="group && $attrs.role !== 'tab' ? selected : undefined"
    :aria-selected="group && $attrs.role === 'tab' ? selected : undefined"
    :tabindex="group && $attrs.role === 'tab' ? (selected ? 0 : -1) : undefined"
    @click="click"
  >
    <Icon v-if="loading && (icon || prependIcon)" icon="mdi-loading" class="animate-spin" :size="icon ? 18 : 16" />
    <Icon v-else-if="typeof icon === 'string'" :icon="icon" :size="18" />
    <Icon v-else-if="prependIcon" :icon="prependIcon" :size="16" />
    <Icon v-if="loading && !icon && !prependIcon" icon="mdi-loading" class="absolute animate-spin" :size="16" />
    <slot v-if="!loading || !icon"></slot>
  </component>
</template>
<script setup lang="ts">
import { computed, inject } from 'vue'
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import { cva } from 'class-variance-authority'
import Icon from '@/shared/ui/icon/Icon.vue'
import { cn } from '@/shared/utils/classes'
import { colorClass, toneClass } from '@/shared/ui/variants'
import { toggleKey } from '@/shared/ui/button/context'
defineOptions({ inheritAttrs: true })
const props = defineProps<{
  icon?: boolean | string
  prependIcon?: string
  color?: string
  variant?: string
  size?: string
  loading?: boolean
  disabled?: boolean
  block?: boolean
  to?: RouteLocationRaw
  href?: string
  type?: 'button' | 'submit' | 'reset'
  value?: unknown
  active?: boolean
  rounded?: string | boolean
  selectedClass?: string
  height?: string | number
}>()
const emit = defineEmits<{ click: [event: MouseEvent] }>()
const group = inject(toggleKey, null)
const selected = computed(() => props.active || (group && group.value.value === props.value))
const blocked = computed(() => props.disabled || props.loading || group?.disabled.value)
const rounding = computed(() =>
  props.rounded === true || props.rounded === 'pill' || props.rounded === 'full'
    ? 'rounded-full'
    : props.rounded === false || props.rounded === '0' || props.rounded === 'none'
      ? 'rounded-none'
      : props.rounded === 'lg'
        ? 'rounded-lg'
        : props.rounded === 'md'
          ? 'rounded-md'
          : props.rounded === 'sm'
            ? 'rounded-sm'
            : ''
)
const heightStyle = computed(() => {
  if (props.height === undefined) return undefined
  const height =
    typeof props.height === 'number' || /^\d+(\.\d+)?$/.test(props.height) ? `${props.height}px` : props.height
  return { height, minHeight: height }
})
const normalizedSize = computed(() =>
  ['x-small', 'small', 'large'].includes(props.size ?? '') ? (props.size as 'small' | 'large' | 'x-small') : 'default'
)
const buttonVariants = cva(
  'ui-button inline-flex shrink-0 items-center justify-center gap-2 rounded-control border border-transparent font-medium leading-5 transition-[color,background-color,border-color,box-shadow] duration-150 focus-visible:ring-2 focus-visible:ring-ring/30 disabled:pointer-events-none disabled:opacity-50',
  {
    variants: {
      size: {
        default: 'min-h-(--control-height) px-4 py-2 text-sm',
        small: 'min-h-(--control-compact) px-3 py-1.5 text-sm',
        'x-small': 'min-h-7 px-2 py-1 text-xs',
        large: 'min-h-12 px-5 py-3 text-base'
      }
    }
  }
)
const appearance = computed(() => {
  if (selected.value) {
    if (props.selectedClass) return props.selectedClass
    if (group) return 'bg-primary text-primary-foreground border-primary font-semibold shadow-sm'
    return 'bg-primary/15 text-primary border-primary/35 font-semibold'
  }
  if (props.variant === 'text')
    return `${colorClass(props.color) || 'text-foreground/85'} hover:bg-muted/80 hover:text-foreground`
  if (props.variant === 'outlined')
    return `border-border/95 bg-(--control-surface) ${colorClass(props.color) || 'text-foreground'} hover:border-input hover:bg-muted/60`
  if (props.variant === 'tonal') return toneClass(props.color ?? 'secondary')
  return props.color
    ? `${toneClass(props.color, true)} hover:brightness-95 active:brightness-90`
    : 'bg-(--control-muted-surface) text-foreground border-border/80 hover:bg-muted'
})
function click(event: MouseEvent) {
  if (blocked.value) {
    event.preventDefault()
    return
  }
  if (group) group.select(props.value)
  emit('click', event)
}
</script>
