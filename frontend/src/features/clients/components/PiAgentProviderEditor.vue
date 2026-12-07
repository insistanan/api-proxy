<template>
  <UiCard v-if="provider" elevation="0" class="provider-editor-card">
    <div class="agent-config-panel-header">
      <div>
        <div class="agent-config-panel-title">{{ provider.name || '新供应商' }}</div>
        <!-- 写入 pi-agent 的 models.json providers 字段 -->
      </div>
      <div class="agent-config-panel-actions">
        <UiTooltip text="连通性测试"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-test-tube" size="small" variant="text" aria-label="测试供应商连通性" :disabled="!isExistingProvider || discovering" :loading="testing" @click="emit('test')" /></template></UiTooltip>
        <UiTooltip text="发现 OpenAI 兼容模型"><template #activator="{ props }"><UiButton v-bind="props" icon="mdi-magnify" size="small" variant="text" aria-label="发现 OpenAI 兼容模型" :disabled="!isExistingProvider || testing || (Boolean(provider.api) && !['openai-completions', 'openai-responses'].includes(provider.api))" :loading="discovering" @click="emit('discover')" /></template></UiTooltip>
        <UiButton color="error" variant="text" size="small" prepend-icon="mdi-delete" :disabled="savingProvider || deletingProvider" @click="emit('remove', provider.localId)">删除</UiButton>
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5">
      <ProxyProtocolPicker v-model="quickPickType">
        选择协议后将自动连接本代理（{{ defaultBaseUrl }}）：协议、Base URL 与密钥自动填充，模型可一键导入
      </ProxyProtocolPicker>

      <div class="grid grid-cols-12 gap-4">
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <UiInput v-model="provider.id" label="供应商标识" variant="outlined" density="comfortable" :disabled="isExistingProvider" />
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <UiInput v-model="provider.name" label="显示名称" variant="outlined" density="comfortable" placeholder="例如 Anthropic" />
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <UiSelect v-model="provider.api" label="API 协议" variant="outlined" density="comfortable" :items="apiProtocols" item-title="title" item-value="value" clearable placeholder="不设置时使用默认协议" />
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <UiInput v-model="provider.baseUrl" label="Base URL" variant="outlined" density="comfortable" placeholder="例如 https://api.anthropic.com" />
        </div>
        <div class="min-w-0 col-span-12 sm:col-span-6">
          <UiInput v-model="provider.apiKey" label="API Key" type="password" variant="outlined" density="comfortable" :placeholder="provider.apiKeyPresent ? '当前：' + provider.apiKeyMasked + '（留空则保留）' : '填写 API Key'" />
        </div>
      </div>
      <UiAccordion variant="accordion" class="mt-2">
        <UiAccordionItem title="高级选项（请求头 / compat / 模型覆盖）">
          <div class="px-4 pb-4">
            <div class="grid grid-cols-12 gap-4">
              <div class="min-w-0 col-span-12 md:col-span-4">
                <JsonPreviewTrigger :data="provider.headersText" title="pi-agent 请求头"><UiTextarea v-model="provider.headersText" label="请求头 JSON" variant="outlined" density="comfortable" rows="4" auto-grow /></JsonPreviewTrigger>
              </div>
              <div class="min-w-0 col-span-12 md:col-span-4">
                <JsonPreviewTrigger :data="provider.compatText" title="pi-agent 兼容配置"><UiTextarea v-model="provider.compatText" label="compat 兼容配置 JSON" variant="outlined" density="comfortable" rows="4" auto-grow /></JsonPreviewTrigger>
              </div>
              <div class="min-w-0 col-span-12 md:col-span-4">
                <JsonPreviewTrigger :data="provider.modelOverridesText" title="pi-agent 模型覆盖"><UiTextarea v-model="provider.modelOverridesText" label="模型覆盖 JSON" variant="outlined" density="comfortable" rows="4" auto-grow /></JsonPreviewTrigger>
              </div>
            </div>
          </div>
        </UiAccordionItem>
      </UiAccordion>

      <div class="flex items-center justify-between mt-6 mb-3">
        <div>
          <div class="text-base font-medium font-bold">模型</div>
        </div>
        <div class="flex gap-2">
          <UiButton size="small" color="secondary" variant="tonal" prepend-icon="mdi-download" :disabled="!quickPickType" @click="emit('import-models')">导入本代理模型</UiButton>
          <UiButton size="small" color="primary" variant="tonal" prepend-icon="mdi-plus" @click="emit('add-model')">添加模型</UiButton>
        </div>
      </div>

      <EmptyState v-if="provider.models.length === 0" variant="inline" icon="mdi-format-list-bulleted" title="添加至少一个模型后，它才会出现在 pi-agent 的模型列表中。" />
      <UiAccordion v-else multiple variant="accordion" class="model-panels">
        <UiAccordionItem v-for="(model, index) in provider.models" :key="model.localId">
          <template #title>
            <div class="flex items-center gap-2 overflow-hidden">
              <span class="font-medium truncate">{{ model.name || model.id || '新模型' }}</span>
              <span v-if="model.id" class="text-xs text-muted-foreground truncate">{{ model.id }}</span>
            </div>
          </template>
          <div class="px-4 pb-4">
            <!-- 主界面：精简字段 -->
            <div class="grid grid-cols-12 gap-4">
              <div class="min-w-0 col-span-12 sm:col-span-6">
                <UiInput v-model="model.id" label="模型 ID" variant="outlined" density="comfortable" placeholder="例如 claude-opus-4-8" />
              </div>
              <div class="min-w-0 col-span-12 sm:col-span-6">
                <UiInput v-model="model.name" label="显示名称" variant="outlined" density="comfortable" placeholder="例如 Claude Opus 4.8" />
              </div>
              <div class="min-w-0 col-span-12 sm:col-span-6">
                <UiSelect v-model="model.reasoning" label="思考能力" variant="outlined" density="comfortable" :items="reasoningOptions" item-title="title" item-value="value" />
              </div>
              <div class="min-w-0 col-span-12 sm:col-span-6 flex items-center">
                <span class="text-sm font-medium font-bold mr-3">输入能力</span>
                <UiCheckbox v-model="model.inputTextEnabled" label="文本" density="compact" hide-details />
                <UiCheckbox v-model="model.inputImage" label="图片（识图）" density="compact" hide-details />
              </div>
            </div>

            <!-- 思考等级映射：常驻展示（不放进折叠面板），仅思考能力启用时显示，与 writer 的 reasoning === true 分支一致 -->
            <div v-if="model.reasoning === true" class="mt-3 mb-1">
              <div class="text-sm font-medium">思考等级</div>
              <!-- 勾选 = 模型支持该等级；右侧可填上游实际取值，留空即等级名；未勾选 = 不支持（pi 中隐藏） -->
            </div>
            <div v-if="model.reasoning === true" class="grid grid-cols-12 gap-4">
              <div v-for="tl in thinkingLevelsList" :key="tl.key" class="min-w-0 col-span-6 sm:col-span-4 md:col-span-3">
                <div class="flex items-center gap-1">
                  <UiCheckbox v-model="model.tlEnabled[tl.key]" :label="tl.label" density="compact" hide-details class="tl-checkbox" />
                  <UiInput v-model="model.tlValue[tl.key]" :disabled="!model.tlEnabled[tl.key]" variant="outlined" density="compact" :placeholder="tl.key" hide-details style="max-width: 100px;" />
                </div>
              </div>
            </div>

            <!-- 高级：上下文窗口 / 费用 / JSON -->
            <UiAccordion variant="accordion" class="mt-2">
              <UiAccordionItem title="高级（上下文窗口 / 费用 / JSON）">
                <div class="px-4 pb-4">
                  <div class="grid grid-cols-12 gap-4">
                    <div class="min-w-0 col-span-12 sm:col-span-6">
                      <UiInput v-model.number="model.contextWindow" label="上下文窗口" type="number" min="0" variant="outlined" density="comfortable" />
                    </div>
                    <div class="min-w-0 col-span-12 sm:col-span-6">
                      <UiInput v-model.number="model.maxTokens" label="最大输出 Token" type="number" min="0" variant="outlined" density="comfortable" />
                    </div>
                  </div>

                  <div class="grid grid-cols-12 gap-4 mt-2">
                    <div class="min-w-0 col-span-6 sm:col-span-3">
                      <UiInput v-model.number="model.costInput" label="费用-输入" type="number" min="0" step="0.01" variant="outlined" density="comfortable" />
                    </div>
                    <div class="min-w-0 col-span-6 sm:col-span-3">
                      <UiInput v-model.number="model.costOutput" label="费用-输出" type="number" min="0" step="0.01" variant="outlined" density="comfortable" />
                    </div>
                    <div class="min-w-0 col-span-6 sm:col-span-3">
                      <UiInput v-model.number="model.costCacheRead" label="费用-缓存读取" type="number" min="0" step="0.01" variant="outlined" density="comfortable" />
                    </div>
                    <div class="min-w-0 col-span-6 sm:col-span-3">
                      <UiInput v-model.number="model.costCacheWrite" label="费用-缓存写入" type="number" min="0" step="0.01" variant="outlined" density="comfortable" />
                    </div>
                  </div>

                  <div class="grid grid-cols-12 gap-4 mt-2">
                    <div class="min-w-0 col-span-12 md:col-span-6">
                      <JsonPreviewTrigger :data="model.headersText" title="pi-agent 模型请求头"><UiTextarea v-model="model.headersText" label="请求头 JSON" variant="outlined" density="comfortable" rows="3" auto-grow /></JsonPreviewTrigger>
                    </div>
                    <div class="min-w-0 col-span-12 md:col-span-6">
                      <JsonPreviewTrigger :data="model.compatText" title="pi-agent 模型兼容配置"><UiTextarea v-model="model.compatText" label="compat JSON" variant="outlined" density="comfortable" rows="3" auto-grow /></JsonPreviewTrigger>
                    </div>
                  </div>
                </div>
              </UiAccordionItem>
            </UiAccordion>

            <div class="flex justify-end mt-2">
              <UiButton size="small" color="error" variant="text" prepend-icon="mdi-delete" @click="emit('remove-model', index)">删除模型</UiButton>
            </div>
          </div>
        </UiAccordionItem>
      </UiAccordion>
    </div>

    <!-- 底部保存条：sticky 常驻视口底部，长表单滚动到底也能直接保存 -->
    <div class="provider-save-bar">
      <UiButton color="primary" prepend-icon="mdi-content-save" :loading="savingProvider" @click="emit('save')">保存</UiButton>
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ProxyProtocolPicker from '@/features/clients/components/ProxyProtocolPicker.vue'
import type { ApiTab } from '@/types'
import type { EditableProvider } from '@/features/clients/utils/piAgentDraft'

const provider = defineModel<EditableProvider | null>('provider', { required: true })
const quickPickType = defineModel<ApiTab | null>('quickPickType', { required: true })
defineProps<{
  defaultBaseUrl: string
  isExistingProvider: boolean
  testing: boolean
  discovering: boolean
  deletingProvider: boolean
  savingProvider: boolean
  thinkingLevelsList: Array<{ key: string; label: string }>
}>()
const emit = defineEmits<{
  test: []
  discover: []
  remove: [localId: string]
  save: []
  'add-model': []
  'remove-model': [index: number]
  'import-models': []
}>()

const apiProtocols = [
  { title: 'Anthropic Messages', value: 'anthropic-messages' },
  { title: 'OpenAI Completions', value: 'openai-completions' },
  { title: 'OpenAI Responses', value: 'openai-responses' },
  { title: 'Google Generative AI', value: 'google-generative-ai' }
]
const reasoningOptions = [
  { title: '未设置', value: null },
  { title: '启用思考', value: true },
  { title: '禁用思考', value: false }
]
</script>

<style scoped>
@reference "@/styles/index.css";

/* 覆盖 agent-config.css 的 overflow-hidden；clip 不建立滚动容器，sticky 才能相对视口生效，圆角裁切效果不变 */
.provider-editor-card {
  @apply [overflow:clip]!;
}

.provider-save-bar {
  @apply sticky bottom-0 [z-index:5] flex justify-end [padding:12px_20px] [background:var(--surface)] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_40%,_transparent)];
}
</style>
