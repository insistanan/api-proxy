<template>
  <label class="ui-switch inline-flex min-h-10 items-center gap-2 text-sm" :class="disabled ? 'opacity-50' : ''"
    ><SwitchRoot
      :model-value="on"
      :aria-label="($attrs['aria-label'] as string) || label"
      :aria-invalid="!!message"
      :aria-describedby="message || hint ? id : undefined"
      :disabled="readonly || disabled || loading"
      class="relative inline-flex h-6 w-11 shrink-0 rounded-full border-2 border-transparent bg-input transition-colors disabled:cursor-not-allowed data-[state=checked]:bg-primary"
      @update:model-value="update"
      ><SwitchThumb
        class="pointer-events-none block size-5 translate-x-0 rounded-full bg-switch-thumb shadow-sm transition-transform data-[state=checked]:translate-x-5 data-[state=checked]:bg-primary-foreground" /></SwitchRoot
    ><span v-if="label">{{ label }}</span
    ><span
      v-if="message || hint"
      :id="id"
      :role="message ? 'alert' : undefined"
      class="text-xs text-muted-foreground"
      >{{ message || hint }}</span
    ></label
  >
</template>
<script setup lang="ts" generic="T = boolean">
import { computed, useId } from 'vue'
import { SwitchRoot, SwitchThumb } from 'reka-ui'
import { useField } from '@/shared/ui/form/context'
const props = defineProps<{
  modelValue?: T
  trueValue?: T
  falseValue?: T
  label?: string
  readonly?: boolean
  errorMessages?: string | string[]
  disabled?: boolean
  loading?: boolean
  hint?: string
  persistentHint?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: T] }>()
const id = useId()
const { disabled, message } = useField(props)
const on = computed(() => (props.trueValue !== undefined ? props.modelValue === props.trueValue : !!props.modelValue))
function update(value: boolean) {
  emit('update:modelValue', (value ? (props.trueValue ?? true) : (props.falseValue ?? false)) as T)
}
</script>
