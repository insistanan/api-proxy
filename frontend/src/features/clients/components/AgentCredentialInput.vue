<template>
  <UiInput
    v-model="value"
    :label="label"
    type="password"
    density="comfortable"
    :placeholder="present ? '当前：' + masked + '（留空则保留）' : placeholder"
  >
    <template v-if="clearable && present" #append-inner>
      <UiButton icon="mdi-delete" size="x-small" variant="text" :title="clearLabel" :aria-label="clearLabel" @click.stop="emit('clear')" />
    </template>
  </UiInput>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'

const value = defineModel<string | undefined>()
withDefaults(defineProps<{
  label?: string
  present?: boolean
  masked?: string
  placeholder?: string
  clearable?: boolean
  clearLabel?: string
}>(), { label: 'API Key', placeholder: '填写 API Key', clearLabel: '清除已保存密钥' })
const emit = defineEmits<{ clear: [] }>()
</script>
