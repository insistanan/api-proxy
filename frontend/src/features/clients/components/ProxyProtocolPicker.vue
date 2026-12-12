<template>
  <section class="agent-config-callout mb-5 channel-quick-pick">
    <div class="agent-config-callout__title">
      <UiIcon size="18">mdi-lightning-bolt</UiIcon>
      填入本代理地址
    </div>
    <div>
      <UiSelect
        v-model="protocol"
        label="模型协议"
        placeholder="选择协议并自动填入本代理地址"
        :items="defaultQuickPickTypeOptions"
        item-title="title"
        item-value="value"
      />
      <p class="mt-1 text-xs text-muted-foreground">选择后填入协议和地址。请核对代理 API 密钥，保存后生效。</p>
      <div v-if="$slots.default" class="text-xs text-muted-foreground mt-1"><slot></slot></div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { defaultQuickPickTypeOptions } from '@/features/clients/composables/useProxyProtocolPick'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import type { ApiTab } from '@/types'

const protocol = defineModel<ApiTab | null>({ required: true })
</script>
