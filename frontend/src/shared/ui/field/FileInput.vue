<template>
  <label class="block min-w-0 text-xs font-medium text-muted-foreground"
    >{{ label
    }}<input
      ref="input"
      :aria-invalid="!!message"
      :aria-describedby="message || hint ? id : undefined"
      :disabled="disabled || readonly"
      :data-disabled="disabled || undefined"
      :accept="accept"
      type="file"
      class="field-surface mt-1 block w-full border-input p-2 text-sm outline-none file:mr-3 file:rounded-control file:border-0 file:bg-muted file:px-3 file:py-1 file:text-foreground"
      @change="change"
    /><span
      v-if="message || hint"
      :id="id"
      :role="message ? 'alert' : undefined"
      :class="{ 'text-destructive': message }"
      >{{ message || hint }}</span
    ></label
  >
</template>
<script setup lang="ts">
import { ref, useId, watch } from 'vue'
import { useField } from '@/shared/ui/form/context'
const props = defineProps<{
  readonly?: boolean
  hint?: string
  errorMessages?: string | string[]
  modelValue?: File | File[] | null
  label?: string
  accept?: string
  disabled?: boolean
}>()
const id = useId()
const input = ref<HTMLInputElement>()
const { disabled, message } = useField(props)
watch(
  () => props.modelValue,
  value => {
    if (!value && input.value) input.value.value = ''
  }
)
const emit = defineEmits<{ 'update:modelValue': [value: File | null] }>()
function change(event: Event) {
  emit('update:modelValue', (event.target as HTMLInputElement).files?.[0] ?? null)
}
</script>
