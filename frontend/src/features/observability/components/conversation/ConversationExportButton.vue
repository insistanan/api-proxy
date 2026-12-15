<template>
  <UiButton
    size="small"
    variant="tonal"
    prepend-icon="mdi-download"
    title="下载此会话所有已保留的轮次（JSON）"
    :loading="loading"
    :disabled="disabled"
    @click="download"
    >{{ loading ? progress : '导出会话轨迹' }}</UiButton
  >
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { exportConversation } from '@/features/observability/services/conversationExport'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import UiButton from '@/shared/ui/button/Button.vue'
import { downloadBlob } from '@/shared/utils/download'

const props = defineProps<{ groupKey: string; disabled: boolean }>()
const auth = useAuthStore()
const { showToast } = useToast()
const loading = ref(false)
const progress = ref('')
const task = useLatestLoad(loading)
watch(
  () => [props.groupKey, auth.generation],
  () => task.invalidate(),
  { flush: 'sync' }
)

function download() {
  progress.value = '正在读取轮次…'
  return task.run(
    signal =>
      exportConversation(props.groupKey, signal, (done, total) => {
        progress.value = `正在导出 ${done}/${total}`
      }),
    ({ filename, blob }) => downloadBlob(filename, blob),
    cause => showToast(`导出会话轨迹失败。${apiErrorText(cause)}`, 'error')
  )
}
</script>
