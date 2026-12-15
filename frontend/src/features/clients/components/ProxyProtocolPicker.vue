<template>
  <ConnectionQuickFill v-model:mode="mode" :protocol="channelProtocol" :disabled="disabled" spacing="mb-5">
    <template #proxy>
      <div>
        <UiSelect
          v-model="protocol"
          label="模型协议"
          placeholder="选择协议并自动填入本代理地址"
          :items="defaultQuickPickTypeOptions"
          item-title="title"
          item-value="value"
          :disabled="disabled"
        />
        <p class="mt-1 text-xs text-muted-foreground">选择后填入协议和地址。请核对代理 API 密钥，保存后生效。</p>
        <div v-if="$slots.default" class="text-xs text-muted-foreground mt-1"><slot></slot></div>
      </div>
    </template>

    <template #channel>
      <div class="space-y-3">
        <div class="grid grid-cols-12 gap-3">
          <UiSelect
            v-model="channelProtocol"
            class="min-w-0 col-span-12 sm:col-span-5"
            label="模型协议"
            placeholder="选择协议筛选渠道"
            :items="defaultQuickPickTypeOptions"
            item-title="title"
            item-value="value"
            :disabled="disabled"
          />
          <div class="min-w-0 col-span-12 sm:col-span-7">
            <DirectChannelSelect
              :protocol="channelProtocol"
              :active="mode === 'channel'"
              :reset-key="providerId"
              :disabled="disabled"
              @select="emit('select-channel', $event)"
            />
          </div>
        </div>
        <p class="text-xs text-muted-foreground">按所选协议列出正常可用的原生渠道，选择后自动填入协议、地址与密钥。</p>
      </div>
    </template>
  </ConnectionQuickFill>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import type { ConversationProtocol } from '@/features/channels'
import DirectChannelSelect from '@/features/clients/components/DirectChannelSelect.vue'
import ConnectionQuickFill from '@/features/clients/components/ConnectionQuickFill.vue'
import { defaultQuickPickTypeOptions } from '@/features/clients/composables/useProxyProtocolPick'
import type { DirectChannelSelection } from '@/features/clients/utils/directChannel'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { ApiTab } from '@/types'

const protocol = defineModel<ApiTab | null>({ required: true })

const props = defineProps<{
  providerId?: string
  currentProtocol?: ConversationProtocol | null
  disabled?: boolean
}>()

const emit = defineEmits<{
  'select-channel': [selection: DirectChannelSelection]
}>()

const mode = ref<'proxy' | 'channel'>('proxy')
const channelProtocol = ref<ConversationProtocol | null>(props.currentProtocol ?? null)

watch(
  () => props.providerId,
  () => {
    channelProtocol.value = props.currentProtocol ?? null
  }
)

watch(
  () => props.currentProtocol,
  next => {
    if (next) channelProtocol.value = next
  }
)

watch(mode, next => {
  if (next === 'channel' && !channelProtocol.value && props.currentProtocol) {
    channelProtocol.value = props.currentProtocol
  }
})
</script>
