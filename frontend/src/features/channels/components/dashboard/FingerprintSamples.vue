<template>
  <section class="space-y-3" aria-label="采样明细">
    <h3 class="text-sm font-semibold">采样明细</h3>
    <ol class="space-y-2">
      <li v-for="sample in samples" :key="sample.index" class="overflow-hidden rounded-card border border-border">
        <div class="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-3">
          <span
            class="flex size-7 shrink-0 items-center justify-center rounded-control text-xs font-semibold tabular-nums"
            :class="appearance(sample.state).surface"
            >{{ sample.index + 1 }}</span
          >
          <span class="text-sm font-medium" :class="appearance(sample.state).text">{{
            fingerprintSampleStates[sample.state]
          }}</span>
          <span class="text-xs tabular-nums text-muted-foreground"
            >{{ sample.count }}/{{ sample.expectedCount }} 个整数<span v-if="sample.durationMs">
              · {{ (sample.durationMs / 1000).toFixed(1) }}s</span
            ></span
          >
          <UiButton
            v-if="retryable && ['failed', 'truncated', 'cancelled'].includes(sample.state)"
            size="x-small"
            variant="tonal"
            prepend-icon="mdi-replay"
            class="ml-auto"
            :disabled="busy"
            @click="emit('retry', sample.index)"
            >重试这一条</UiButton
          >
        </div>
        <div
          v-if="sample.error"
          class="mx-3.5 mb-3 rounded-control bg-destructive/5 px-3 py-2 text-xs leading-5 text-destructive"
        >
          <details v-if="sample.error.length > 160">
            <summary class="cursor-pointer break-words">{{ conciseError(sample.error) }}</summary>
            <p class="mt-2 whitespace-pre-wrap break-words">{{ sample.error }}</p>
          </details>
          <p v-else class="break-words">{{ sample.error }}</p>
        </div>
        <details class="group border-t border-border/70">
          <summary
            class="flex cursor-pointer list-none items-center justify-between gap-3 px-3.5 py-2 text-xs text-muted-foreground transition-colors hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring"
          >
            查看采样详情<UiIcon
              icon="mdi-chevron-down"
              :size="15"
              class="shrink-0 transition-transform group-open:rotate-180"
            />
          </summary>
          <div class="space-y-3 border-t border-border/70 bg-muted/20 p-3.5 text-xs">
            <p v-if="sample.responseModel" class="break-words text-muted-foreground">
              上游自报模型：{{ sample.responseModel }}
            </p>
            <div>
              <p class="mb-1.5 font-medium text-muted-foreground">挑战内容</p>
              <p class="whitespace-pre-wrap break-words leading-6">{{ sample.prompt }}</p>
            </div>
            <div>
              <p class="mb-1.5 font-medium text-muted-foreground">原始回答</p>
              <pre
                class="max-h-44 overflow-auto whitespace-pre-wrap break-words rounded-control border border-border bg-card p-3 font-mono leading-6"
                >{{ sample.text || '尚未收到回答' }}</pre>
            </div>
          </div>
        </details>
      </li>
    </ol>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import type { FingerprintSample } from '@/types/model-fingerprint'
import {
  conciseError,
  fingerprintSampleAppearance,
  fingerprintSampleStates
} from '@/features/channels/utils/fingerprintPresentation'

defineProps<{ samples: FingerprintSample[]; busy: boolean; retryable: boolean }>()
const emit = defineEmits<{ retry: [index: number] }>()
const appearance = fingerprintSampleAppearance
</script>
