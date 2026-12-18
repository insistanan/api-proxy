<template>
  <div class="overflow-hidden rounded-control border border-border">
    <div class="flex items-center justify-between gap-3 bg-muted px-3 py-1.5 text-xs text-muted-foreground">
      <span>{{ language || '原文' }}</span><UiButton size="x-small" variant="text" @click="copyText(text)"
        >复制整段代码</UiButton
      >
    </div>
    <pre
      tabindex="0"
      aria-label="代码"
      class="max-h-120 overflow-auto bg-muted/30 p-3 text-sm leading-6"
    ><code><span v-for="(token, index) in tokens" :key="index" :class="codeTokenClasses[token.kind]">{{ token.text }}</span></code></pre>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { codeTokens, codeTokenClasses } from '@/shared/components/data/codeTokens'
const props = defineProps<{ text: string; language?: string }>()
const { copyText } = useClipboard()
const tokens = computed(() => codeTokens(props.text, props.language ?? ''))
</script>
