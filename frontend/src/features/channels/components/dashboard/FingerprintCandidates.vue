<template>
  <ol class="space-y-1 tabular-nums">
    <li v-for="(candidate, index) in candidates" :key="candidate.model" class="flex items-baseline gap-2">
      <span class="text-muted-foreground">{{ index + 1 }}.</span>
      <span class="min-w-0 flex-1 [overflow-wrap:anywhere]">{{ candidate.display_name || candidate.model }}</span>
      <span>{{ candidate.score.toFixed(3) }}</span>
      <span class="min-w-12 text-right text-muted-foreground">{{
        candidate.probability == null ? '未校准' : `${(candidate.probability * 100).toFixed(1)}%`
      }}</span>
    </li>
  </ol>
</template>
<script setup lang="ts">
import type { FingerprintAnalysis } from '@/types/model-fingerprint'

defineProps<{ candidates: FingerprintAnalysis['results'] }>()
</script>
