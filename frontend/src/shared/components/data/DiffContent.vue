<template>
  <div class="overflow-hidden rounded-control border border-border">
    <div class="flex flex-wrap items-center gap-3 bg-muted px-3 py-2 text-xs">
      <span class="min-w-0 flex-1 break-all text-muted-foreground">{{ view.description }}</span>
      <span class="text-success">+{{ view.added }}</span
      ><span class="text-destructive">−{{ view.removed }}</span>
      <UiButton size="x-small" variant="text" @click="raw = !raw">{{ raw ? '查看改动' : '查看原文' }}</UiButton>
      <UiButton size="x-small" variant="text" @click="copyText(text)">复制已读取内容</UiButton>
    </div>
    <pre v-if="raw" tabindex="0" aria-label="差异原文" class="max-h-120 overflow-auto p-3 text-sm">{{ text }}</pre>
    <div
      v-else
      class="max-h-120 overflow-auto font-mono text-sm leading-6"
      role="region"
      aria-label="记录内代码改动"
      tabindex="0"
    >
      <div
        v-for="(line, index) in view.lines"
        :key="index"
        class="flex min-w-max"
        :class="
          line.kind === 'add'
            ? 'bg-success/10 text-success'
            : line.kind === 'remove'
              ? 'bg-destructive/10 text-destructive'
              : line.kind === 'header' || line.kind === 'hunk'
                ? 'bg-muted text-primary'
                : ''
        "
      >
        <span
          class="sticky left-0 w-14 shrink-0 select-none bg-card/95 px-2 text-right text-xs text-muted-foreground"
          aria-hidden="true"
          >{{ line.old }}</span
        >
        <span
          class="sticky left-14 w-14 shrink-0 select-none bg-card/95 px-2 text-right text-xs text-muted-foreground"
          aria-hidden="true"
          >{{ line.next }}</span
        >
        <pre class="px-3">{{ line.text || ' ' }}</pre>
      </div>
    </div>
    <p v-if="view.truncated && !raw" class="border-t border-border px-3 py-2 text-xs text-muted-foreground">
      改动视图展示前 2000 行，更多内容可切换原文查看；计数只包含已展示行。
    </p>
  </div>
</template>
<script setup lang="ts">
import { computed, ref } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { diffLines } from '@/shared/components/data/diffLines'
const props = defineProps<{ text: string }>()
const raw = ref(false),
  { copyText } = useClipboard()
const view = computed(() => diffLines(props.text))
</script>
