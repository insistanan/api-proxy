<template>
  <AppDialog v-model="visible" title="请求流量详情" size="xl">
    <RequestLogDetail
      v-if="requestId"
      :request-id="requestId"
      :source-version="sourceVersion"
      @locate="emit('locate', $event)"
    />
  </AppDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import RequestLogDetail from '@/features/observability/components/log-panels/RequestLogDetail.vue'

const requestId = defineModel<string>({ required: true })
defineProps<{ sourceVersion?: string }>()
const emit = defineEmits<{ locate: [id: string] }>()
const visible = computed({
  get: () => Boolean(requestId.value),
  set: (open: boolean) => {
    if (!open) requestId.value = ''
  }
})
</script>
