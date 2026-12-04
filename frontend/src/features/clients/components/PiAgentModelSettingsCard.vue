<template>
  <UiCard elevation="0" class="agent-config-panel mb-5">
    <div class="agent-config-panel-header">
      <div>
        <div class="agent-config-panel-title">默认模型设置</div>
        <!-- 写入 pi-agent 的 settings.json，其余字段保持不变 -->
      </div>
      <UiButton color="primary" prepend-icon="mdi-content-save" :loading="saving" @click="emit('save')">保存设置</UiButton>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5">
      <div class="grid grid-cols-12 gap-4">
        <div class="min-w-0 col-span-12 md:col-span-6">
          <UiSelect v-model="modelSettings.defaultProvider" label="默认供应商" placeholder="未设置" variant="outlined" density="comfortable" :items="providerItems" item-title="title" item-value="value" clearable />
        </div>
        <div class="min-w-0 col-span-12 md:col-span-6">
          <UiInput v-model="modelSettings.defaultModel" label="默认模型" variant="outlined" density="comfortable" placeholder="例如 anthropic/claude-opus-4-8" />
        </div>
        <div class="min-w-0 col-span-12 md:col-span-6">
          <UiSelect v-model="modelSettings.defaultThinkingLevel" label="默认思考等级" placeholder="未设置" variant="outlined" density="comfortable" :items="thinkingLevelsSettings" item-title="title" item-value="value" clearable />
        </div>
      </div>
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed } from 'vue'
import type { EditableProvider, ModelSettingsDraft } from '@/features/clients/utils/piAgentDraft'

const modelSettings = defineModel<ModelSettingsDraft>({ required: true })
const props = defineProps<{ providers: EditableProvider[]; thinkingLevelsSettings: Array<{ title: string; value: string }>; saving: boolean }>()
const emit = defineEmits<{ save: [] }>()

const providerItems = computed(() => props.providers.map(provider => ({ title: provider.name || provider.id, value: provider.id })))
</script>
