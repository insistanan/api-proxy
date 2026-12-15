<template>
  <UiInput
    v-model="value"
    :label="label"
    type="password"
    density="comfortable"
    autocomplete="new-password"
    persistent-hint
    :hint="
      value
        ? '保存时写入新密钥'
        : action === 'remove'
          ? '保存时清除已有密钥'
          : present
            ? '留空保留已有密钥'
            : '未填写密钥'
    "
    :placeholder="present ? '已有密钥' : placeholder"
  >
    <template v-if="clearable && present" #append-inner>
      <UiButton
        color="error"
        size="small"
        variant="text"
        :title="clearLabel"
        :aria-label="clearLabel"
        @click.stop="emit('clear')"
        >清除</UiButton
      >
    </template>
  </UiInput>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'

const value = defineModel<string | undefined>()
withDefaults(
  defineProps<{
    label?: string
    present?: boolean
    masked?: string
    action?: string
    placeholder?: string
    clearable?: boolean
    clearLabel?: string
  }>(),
  { label: 'API Key', placeholder: '填写 API Key', clearLabel: '清除已保存密钥' }
)
const emit = defineEmits<{ clear: [] }>()
</script>
