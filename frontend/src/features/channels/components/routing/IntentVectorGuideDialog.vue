<template>
  <AppDialog v-model="vectorGuide" title="先准备向量模型" size="md" :busy="localBusy">
    <div class="intent-stack">
      <p class="text-sm">语义匹配需要本地模型就绪，或配置已有 Embeddings 渠道。</p>
      <LocalEmbeddingSettings @status="emit('status', $event)" @busy="emit('busy', $event)" />
      <UiButton v-if="localStatus?.ready" variant="tonal" @click="emit('continue-local')">使用本地模型并继续</UiButton>
      <hr class="border-0 border-t border-border" />
      <UiButton v-if="embeddings.length" variant="tonal" @click="emit('use-remote')">使用已有 Embeddings 渠道</UiButton>
      <p v-else class="text-sm text-muted-foreground">暂无可用的 Embeddings 渠道，请先添加并启用渠道、配置密钥。</p>
      <template v-if="draft && draft.embeddingSource === 'remote' && embeddings.length">
        <UiSelect
          v-model="draft.embeddingChannel"
          :items="embeddings"
          item-title="name"
          item-value="id"
          label="Embeddings 渠道"
          @update:model-value="emit('select-embedding-channel', $event)"
        />
        <UiInput v-model="draft.embeddingModel" label="向量模型名称" />
        <UiButton
          variant="tonal"
          :disabled="!draft.embeddingChannel || !draft.embeddingModel.trim()"
          @click="emit('continue-remote')"
          >选择渠道并继续</UiButton
        >
      </template>
    </div>
    <template #actions
      ><UiButton :disabled="localBusy" @click="vectorGuide = false">{{
        vectorReason ? '稍后配置' : '完成'
      }}</UiButton></template
    >
  </AppDialog>
</template>
<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import LocalEmbeddingSettings from '@/features/channels/components/routing/LocalEmbeddingSettings.vue'
import type { IntentConfig, IntentOptions, LocalStatus } from '@/features/channels/services/intent'

defineProps<{
  embeddings: IntentOptions['embeddings']
  localBusy: boolean
  localStatus?: LocalStatus
  vectorReason: string
}>()
const vectorGuide = defineModel<boolean>({ required: true })
const draft = defineModel<IntentConfig | undefined>('draft', { required: true })
const emit = defineEmits<{
  status: [status: LocalStatus]
  busy: [busy: boolean]
  'continue-local': []
  'continue-remote': []
  'use-remote': []
  'select-embedding-channel': [id: string]
}>()
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-stack {
  @apply grid min-w-0 gap-4;
}
</style>
