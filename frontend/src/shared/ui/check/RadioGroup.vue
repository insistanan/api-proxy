<template>
  <div
    role="radiogroup"
    :aria-label="label"
    :aria-invalid="!!message"
    :aria-describedby="message || hint ? id : undefined"
    tabindex="-1"
    class="flex gap-3"
    :class="inline ? 'flex-row flex-wrap' : 'flex-col'"
  >
    <slot></slot><span v-if="message || hint" :id="id" class="text-xs">{{ message || hint }}</span>
  </div>
</template>
<script setup lang="ts" generic="T">
import { computed, provide, useId } from 'vue'
import { radioKey } from '@/shared/ui/check/context'
import { useField } from '@/shared/ui/form/context'
const props = defineProps<{
  modelValue?: T
  inline?: boolean
  readonly?: boolean
  disabled?: boolean
  label?: string
  hint?: string
  errorMessages?: string | string[]
}>()
const id = useId()
const { disabled, message } = useField(props)
const emit = defineEmits<{ 'update:modelValue': [value: T] }>()
provide(radioKey, {
  name: id,
  disabled: computed(() => !!disabled.value || !!props.readonly),
  value: computed(() => props.modelValue),
  select: value => emit('update:modelValue', value as T)
})
</script>
