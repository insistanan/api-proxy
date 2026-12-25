<template>
  <AppDialog
    v-model="purgeDialog"
    title="清理日志"
    :description="`永久删除${purgeScope === 'all' ? '全部日期' : purgeDate || '所选日期'}的运行日志、请求正文与请求记录。删除后不可恢复。`"
    size="sm"
    :busy="purging"
    :confirm="{
      text: purgeScope === 'all' ? '确认清理全部' : '确认清理该日',
      color: 'error',
      variant: 'flat',
      icon: 'mdi-delete',
      loading: purging,
      disabled: purgeScope === 'day' && !purgeDate
    }"
    @confirm="confirmPurge"
  >
    <UiToggleGroup v-model="purgeScope" class="mb-3">
      <UiButton value="day" size="small">按天清理</UiButton>
      <UiButton value="all" size="small">清理全部</UiButton>
    </UiToggleGroup>
    <UiSelect
      v-if="purgeScope === 'day'"
      v-model="purgeDate"
      :items="purgeDateItems"
      item-title="title"
      item-value="date"
      label="选择要清理的日期"
      :loading="purgeDatesLoading"
      no-data-text="数据库中暂无可清理的日志"
    />
    <UiAlert v-if="purgeError" type="error" class="mt-3">
      {{ purgeError }}
    </UiAlert>
  </AppDialog>
</template>

<script setup lang="ts">
import { errorMessage } from '@/shared/utils/errors'
import { computed, ref, watch } from 'vue'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useLogsStore } from '@/features/observability/stores/logs'
import { observabilityApi } from '@/api/observability'
import type { LogAvailableDate } from '@/types'

const purgeDialog = defineModel<boolean>({ required: true })
const emit = defineEmits<{ purged: [count: number] }>()
const logsStore = useLogsStore()
const purgeScope = ref<'day' | 'all'>('day')
const purgeDate = ref('')
const purgeDates = ref<LogAvailableDate[]>([])
const purgeDatesLoading = ref(false)
const purging = computed(() => logsStore.purging)
const purgeError = ref('')

const purgeDateItems = computed(() =>
  purgeDates.value.map(item => ({
    title: `${item.date}（${item.count} 条）`,
    date: item.date
  }))
)

watch(purgeDialog, open => {
  if (!open) return
  purgeScope.value = 'day'
  purgeError.value = ''
  return runWithBusy(
    purgeDatesLoading,
    async () => {
      const response = await observabilityApi.getLogDates()
      purgeDates.value = response.dates || []
      if (!purgeDate.value && purgeDates.value.length > 0) {
        purgeDate.value = purgeDates.value[0].date
      }
    },
    err => {
      purgeError.value = errorMessage(err, '加载可清理日期失败')
    }
  )
})

const confirmPurge = async () => {
  if (purging.value) return
  purgeError.value = ''
  try {
    const payload: { scope: 'all' | 'day'; date?: string } =
      purgeScope.value === 'all' ? { scope: 'all' } : { scope: 'day', date: purgeDate.value }
    const total = await logsStore.purgeLogs(payload)
    purgeDialog.value = false
    purgeDates.value = []
    purgeDate.value = ''
    emit('purged', total)
  } catch (err) {
    purgeError.value = errorMessage(err, '清理日志失败')
  }
}
</script>
