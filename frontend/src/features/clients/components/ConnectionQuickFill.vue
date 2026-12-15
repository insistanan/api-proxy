<template>
  <section class="agent-config-callout channel-quick-pick" :class="spacing">
    <div class="agent-config-callout__header">
      <div class="agent-config-callout__title">
        <UiIcon size="18">mdi-lightning-bolt</UiIcon>
        快速连接
      </div>
      <UiToggleGroup v-model="mode" :disabled="disabled">
        <UiButton size="small" variant="text" value="proxy">连接本代理</UiButton>
        <UiButton size="small" variant="text" value="channel">直连渠道</UiButton>
      </UiToggleGroup>
    </div>

    <slot v-if="mode === 'proxy'" name="proxy">
      <div>
        <UiButton
          color="primary"
          variant="tonal"
          prepend-icon="mdi-link-variant"
          :loading="connecting"
          :disabled="disabled"
          @click="emit('connect-proxy')"
        >
          填入代理地址 {{ defaultBaseUrl }}
        </UiButton>
      </div>
    </slot>

    <slot v-else name="channel">
      <div>
        <DirectChannelSelect
          :protocol="protocol"
          :active="mode === 'channel'"
          :disabled="disabled"
          @select="emit('select-channel', $event)"
        />
        <p class="mt-1 text-xs text-muted-foreground">选择渠道后自动填入上游地址与密钥，保存后生效。</p>
      </div>
    </slot>
  </section>
</template>

<script setup lang="ts">
import type { ConversationProtocol } from '@/features/channels'
import DirectChannelSelect from '@/features/clients/components/DirectChannelSelect.vue'
import type { DirectChannelSelection } from '@/features/clients/utils/directChannel'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'

withDefaults(
  defineProps<{
    protocol: ConversationProtocol | null
    defaultBaseUrl?: string
    connecting?: boolean
    disabled?: boolean
    spacing?: string
  }>(),
  { spacing: 'mb-4' }
)

const emit = defineEmits<{
  'connect-proxy': []
  'select-channel': [selection: DirectChannelSelection]
}>()

const mode = defineModel<'proxy' | 'channel'>('mode', { default: 'proxy' })
</script>
