<template>
  <section class="space-y-2" aria-label="成员模型与渠道">
    <h3 class="text-sm font-semibold">此成员的模型与渠道</h3>
    <ChannelPicker
      v-model="routing.channelId" v-model:selected-protocol="routing.protocol" v-model:selected-pool="routing.poolId" v-model:selected-model="routing.model"
      :options="options" :loading="loading" :disabled="disabled" :error="error" allow-auto allow-scope show-model model-label="指定模型（留空使用历史常用模型）" @valid="emit('valid', $event)" />
    <p class="text-xs text-muted-foreground">下拉选项按协议、分组与渠道区分，选中后固定对应渠道。也可先限定协议或分组，再直接输入实际模型 ID；留空使用 {{ historyModel || '历史常用模型' }}。设置用于发言、人设更新与头像描述，实际生图仍使用生图渠道。</p>
    <UiButton v-if="error" variant="text" size="sm" :disabled="loading || disabled" @click="load">重新加载渠道</UiButton>
  </section>
</template>
<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { MemberRouting } from '@/types/insights'
import type { ChannelSelectionOption } from '@/types/channel-selection'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import { useAuthStore } from '@/shared/stores/auth'
import { apiErrorText } from '@/shared/services/http'
import { groupchat } from '@/features/insights/groupchat/services/chat'

defineProps<{ disabled?: boolean; historyModel: string }>()
const routing = defineModel<MemberRouting>({ required: true })
const emit = defineEmits<{ valid: [value: boolean] }>()
const auth = useAuthStore()
const options = ref<ChannelSelectionOption[]>([])
const loading = ref(true)
const error = ref('')
let controller: AbortController | undefined
async function load() {
  controller?.abort()
  const request = new AbortController()
  controller = request
  const generation = auth.generation
  loading.value = true
  error.value = ''
  try {
    const result = await groupchat.routeOptions(request.signal)
    if (!request.signal.aborted && generation === auth.generation) options.value = result.options
  } catch (err) {
    if (!request.signal.aborted && generation === auth.generation) error.value = apiErrorText(err)
  } finally {
    if (controller === request) loading.value = false
  }
}
watch(() => auth.generation, () => { controller?.abort(); options.value = []; error.value = '' })
onMounted(load)
onBeforeUnmount(() => controller?.abort())
</script>
