<template>
  <div :class="cn('ui-field-root min-w-0', $attrs.class as string)" :style="$attrs.style as StyleValue">
    <label v-if="label" :for="id" class="mb-1.5 block text-xs font-medium text-muted-foreground"
      >{{ label }}<span v-if="required" class="ml-1 text-destructive">*</span></label
    >
    <div
      class="ui-field field-surface flex items-center gap-2 px-3"
      :data-disabled="disabled || undefined"
      :class="[
        message || error ? 'border-destructive' : 'border-input',
        density === 'compact'
          ? 'min-h-(--control-compact)'
          : density === 'comfortable'
            ? 'min-h-11'
            : 'min-h-(--control-height)',
        variant === 'filled' ? 'bg-muted' : variant === 'plain' ? 'border-transparent shadow-none' : ''
      ]"
      :aria-busy="loading || undefined"
    >
      <Icon v-if="prependInnerIcon" :icon="prependInnerIcon" :size="16" class="text-muted-foreground" />
      <input
        :id="id"
        v-bind="nativeAttrs"
        :type="type === 'password' && passwordToggle && passwordVisible ? 'text' : (type ?? 'text')"
        :value="modelValue ?? ''"
        :disabled="disabled"
        :required="required"
        :readonly="readonly"
        :aria-invalid="!!message || !!error"
        :aria-describedby="showDetails ? `${id}-message` : undefined"
        class="min-w-0 flex-1 bg-transparent text-sm outline-none! placeholder:text-muted-foreground/70 disabled:cursor-not-allowed"
        :class="density === 'compact' ? 'py-1' : 'py-2'"
        @input="input"
        @focus="focused = true"
        @blur="
          () => {
            focused = false
            validate()
          }
        "
      />
      <button
        v-if="!readonly && clearable && modelValue !== '' && modelValue != null"
        type="button"
        aria-label="清空"
        :disabled="disabled"
        class="text-muted-foreground"
        @click="emit('update:modelValue', null as T)"
      >
        <Icon icon="mdi-close" :size="14" />
      </button>
      <slot name="append-inner"></slot>
      <button
        v-if="type === 'password' && passwordToggle"
        type="button"
        :aria-label="passwordVisible ? '隐藏密码' : '显示密码'"
        :aria-controls="id"
        :title="passwordVisible ? '隐藏密码' : '显示密码'"
        :disabled="disabled"
        class="grid size-8 shrink-0 place-items-center rounded-control text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/30 disabled:cursor-not-allowed disabled:opacity-50"
        @mousedown.prevent
        @click="passwordVisible = !passwordVisible"
      >
        <Icon :icon="passwordVisible ? 'mdi-eye-off' : 'mdi-eye-outline'" :size="18" />
      </button>
      <Icon v-if="loading" icon="mdi-loading" :size="16" class="animate-spin" />
    </div>
    <p
      v-if="showDetails"
      :id="`${id}-message`"
      class="mt-1 text-xs leading-5"
      :class="message ? 'text-destructive' : 'text-muted-foreground'"
      :role="message ? 'alert' : undefined"
    >
      {{ message || (showHint ? hint : '') }}
      <span v-if="counter" class="float-right ml-3"
        >{{ String(modelValue ?? '').length }}<template v-if="counter !== true"> / {{ counter }}</template></span
      >
    </p>
  </div>
</template>
<script setup lang="ts" generic="T extends string | number | null | undefined = string">
import { computed, ref, useAttrs, useId, type StyleValue } from 'vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import { cn } from '@/shared/utils/classes'
import { useField, type ValidationRule } from '@/shared/ui/form/context'
defineOptions({ inheritAttrs: false })
const props = defineProps<{
  modelValue?: T
  modelModifiers?: { number?: boolean; trim?: boolean }
  label?: string
  type?: string
  passwordToggle?: boolean
  disabled?: boolean
  required?: boolean
  readonly?: boolean
  rules?: ValidationRule<T>[]
  errorMessages?: string | string[]
  error?: boolean
  prependInnerIcon?: string
  clearable?: boolean
  hint?: string
  persistentHint?: boolean
  hideDetails?: boolean | string
  variant?: string
  density?: string
  loading?: boolean
  counter?: string | number | boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: T] }>()
const attrs = useAttrs()
const nativeAttrs = computed(() =>
  Object.fromEntries(Object.entries(attrs).filter(([key]) => !['class', 'style'].includes(key)))
)
const generatedId = useId()
const id = computed(() => String(attrs.id ?? generatedId))
const { disabled, message, validate } = useField(props)
const focused = ref(false)
const passwordVisible = ref(false)
const showHint = computed(() => !!props.hint && (props.persistentHint || focused.value))
const showDetails = computed(
  () => !!message.value || (props.hideDetails !== true && (showHint.value || !!props.counter))
)
function input(event: Event) {
  let value: string | number = (event.target as HTMLInputElement).value
  if (props.modelModifiers?.trim) value = value.trim()
  if (props.modelModifiers?.number && value !== '') {
    const parsed = parseFloat(value)
    if (!Number.isNaN(parsed)) value = parsed
  }
  emit('update:modelValue', value as T)
}
defineExpose({ validate })
</script>
