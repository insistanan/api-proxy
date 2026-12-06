<template>
  <div v-if="forest.timer?.auto.pending" class="rounded-control border border-primary/30 bg-primary/5 p-4" role="status">
    <p class="font-medium">已经忙了一阵，给自己一点休息时间吧。</p><p class="mt-1 text-sm text-muted-foreground">连续活动已满 50 分钟。提醒不会替你开启计时或种下专注树。</p>
    <div class="mt-3 flex flex-wrap gap-2"><UiButton size="small" :loading="busy" @click="act('rest')">休息 {{ preferences.value.rest }} 分钟</UiButton><UiButton size="small" variant="text" :disabled="busy" @click="act('snooze')">再干一会儿 · 10 分钟后提醒</UiButton></div>
    <p v-if="error" role="alert" class="mt-2 text-sm text-destructive">{{ error }}</p>
  </div>
</template>
<script setup lang="ts">
import { ref } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { formatTimerActionError, useForest } from '@/features/usage-journal/forest/store'
import { useTimerPreferences } from '@/features/usage-journal/forest/timer-preferences'
const forest = useForest(), preferences = useTimerPreferences(), busy = ref(false), error = ref('')
async function act(action: 'rest' | 'snooze') {
  if (busy.value) return
  busy.value = true; error.value = ''
  try { if (action === 'rest') await forest.command('rest', preferences.value.rest); else await forest.autoBreak('snooze') }
  catch (cause) { error.value = await formatTimerActionError(cause, () => forest.refreshTimer()) }
  finally { busy.value = false }
}
</script>
