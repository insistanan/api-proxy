<template>
  <form ref="form" novalidate>
    <fieldset :disabled="disabled" class="min-w-0 border-0 p-0"><slot></slot></fieldset>
  </form>
</template>
<script setup lang="ts">
import { computed, nextTick, provide, ref } from 'vue'
import { formKey } from '@/shared/ui/form/context'
const props = defineProps<{ disabled?: boolean }>()
const form = ref<HTMLFormElement>()
const fields = new Set<() => Promise<boolean>>()
provide(formKey, {
  disabled: computed(() => !!props.disabled),
  register: validate => {
    fields.add(validate)
    return () => fields.delete(validate)
  }
})
async function validate() {
  const valid = (await Promise.all([...fields].map(field => field()))).every(Boolean)
  if (!valid) {
    await nextTick()
    const target = form.value?.querySelector<HTMLElement>('[aria-invalid="true"]:not(:disabled)')
    if (target) {
      for (let node = target.parentElement; node; node = node.parentElement) {
        if (node instanceof HTMLDetailsElement) node.open = true
      }
      target.focus()
    }
  }
  return { valid }
}
defineExpose({ validate })
</script>
