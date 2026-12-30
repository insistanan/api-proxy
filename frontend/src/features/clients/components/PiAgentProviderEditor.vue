<template>
  <AgentProviderCard
    v-if="provider"
    :title="provider.name || '新供应商'"
    :remove-disabled="savingProvider || deletingProvider"
    @remove="emit('remove', provider.localId)"
  >
    <template #actions>
      <TooltipButton
        text="连通性测试"
        icon="mdi-test-tube"
        aria-label="测试供应商连通性"
        :disabled="!isExistingProvider || discovering"
        :loading="testing"
        @click="emit('test')"
      />
      <TooltipButton
        text="发现 OpenAI 兼容模型"
        icon="mdi-magnify"
        aria-label="发现 OpenAI 兼容模型"
        :disabled="
          !isExistingProvider ||
          testing ||
          (Boolean(provider.api) && !['openai-completions', 'openai-responses'].includes(provider.api))
        "
        :loading="discovering"
        @click="emit('discover')"
      />
    </template>
    <ProxyProtocolPicker
      v-model="quickPickType"
      :provider-id="provider.localId"
      :current-protocol="currentProtocol"
      @select-channel="emit('select-channel', $event)"
    >
      <span v-if="defaultBaseUrl">本代理地址 {{ defaultBaseUrl }}</span>
    </ProxyProtocolPicker>

    <div class="grid grid-cols-12 gap-4">
      <UiInput
        v-model="provider.id"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="供应商标识"
        density="comfortable"
        :disabled="isExistingProvider"
      />
      <UiInput
        v-model="provider.name"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="显示名称"
        density="comfortable"
        placeholder="例如 Anthropic"
      />
      <UiSelect
        v-model="provider.api"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="API 协议"
        :items="apiOptions"
        item-title="title"
        item-value="value"
        clearable
        placeholder="不设置时使用默认协议"
      />
      <UiSelect
        v-if="oauthOptions.length"
        v-model="provider.oauth"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="OAuth"
        :items="oauthOptions"
        item-title="title"
        item-value="value"
        clearable
        placeholder="不使用 OAuth"
        hint="已有 OAuth 配置时留空会保留原值"
        persistent-hint
      />
      <UiInput
        v-model="provider.baseUrl"
        class="min-w-0 col-span-12 sm:col-span-6"
        label="Base URL"
        density="comfortable"
        placeholder="例如 https://api.anthropic.com"
      />
      <AgentCredentialInput
        v-model="provider.apiKey"
        class="min-w-0 col-span-12 sm:col-span-6"
        :present="provider.apiKeyPresent"
        :masked="provider.apiKeyMasked"
      />
    </div>
    <UiAccordion class="mt-2">
      <UiAccordionItem :title="advancedChanged ? '高级选项 · 未保存' : '高级选项（请求头 / compat / 模型覆盖）'">
        <div class="px-4 pb-4">
          <div class="grid grid-cols-12 gap-4">
            <div class="min-w-0 col-span-12 md:col-span-4">
              <JsonPreviewTrigger :data="provider.headersText" :title="`${clientLabel} 请求头`"
                ><UiTextarea v-model="provider.headersText" label="请求头 JSON" rows="4" auto-grow
              /></JsonPreviewTrigger>
            </div>
            <div class="min-w-0 col-span-12 md:col-span-4">
              <JsonPreviewTrigger :data="provider.compatText" :title="`${clientLabel} 兼容配置`"
                ><UiTextarea v-model="provider.compatText" label="compat 兼容配置 JSON" rows="4" auto-grow
              /></JsonPreviewTrigger>
            </div>
            <div class="min-w-0 col-span-12 md:col-span-4">
              <JsonPreviewTrigger :data="provider.modelOverridesText" :title="`${clientLabel} 模型覆盖`"
                ><UiTextarea v-model="provider.modelOverridesText" label="模型覆盖 JSON" rows="4" auto-grow
              /></JsonPreviewTrigger>
            </div>
          </div>
        </div>
      </UiAccordionItem>
    </UiAccordion>

    <AgentProviderModels
      :target="provider.id || provider.name || '新供应商'"
      :can-import="Boolean(quickPickType)"
      :models="provider.models"
      :baseline="baseline?.models"
      :model-id="model => model.id"
      :model-key="model => model.localId"
      multiple
      :empty-title="`添加至少一个模型后，它才会出现在 ${clientLabel} 的模型列表中。`"
      header-spacing="mt-6"
      @add="emit('add-model')"
      @remove="(_, index) => emit('remove-model', index)"
      @import="emit('import-models')"
    >
      <template #default="{ model }">
        <!-- 主界面：精简字段 -->
        <div class="grid grid-cols-12 gap-4">
          <UiInput
            v-model="model.id"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="模型 ID"
            density="comfortable"
            placeholder="例如 claude-opus-4-8"
          />
          <UiInput
            v-model="model.name"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="显示名称"
            density="comfortable"
            placeholder="例如 Claude Opus 4.8"
          />
          <UiSelect
            v-model="model.reasoning"
            class="min-w-0 col-span-12 sm:col-span-6"
            label="思考能力"
            :items="reasoningOptions"
            item-title="title"
            item-value="value"
          />
          <div class="min-w-0 col-span-12 sm:col-span-6 flex items-center">
            <span class="text-sm font-medium font-bold mr-3">输入能力</span>
            <UiCheckbox v-model="model.input" value="text" label="文本" density="compact" hide-details />
            <UiCheckbox v-model="model.input" value="image" label="图片（识图）" density="compact" hide-details />
          </div>
        </div>

        <div v-if="model.reasoning === true" class="mt-3 mb-1">
          <div class="text-sm font-medium">思考等级</div>
          <p class="text-xs text-muted-foreground">
            勾选模型支持的等级，可填写上游取值。普通等级留空使用默认映射；极高和最高留空使用等级名。
          </p>
        </div>
        <div v-if="model.reasoning === true" class="grid grid-cols-12 gap-4">
          <div v-for="tl in thinkingLevelsList" :key="tl.key" class="min-w-0 col-span-6 sm:col-span-4 md:col-span-3">
            <div class="flex items-center gap-1">
              <UiCheckbox
                v-model="model.thinkingLevels[tl.key].enabled"
                :label="tl.label"
                density="compact"
                hide-details
                class="tl-checkbox"
              />
              <UiInput
                v-model="model.thinkingLevels[tl.key].value"
                :disabled="!model.thinkingLevels[tl.key].enabled"
                density="compact"
                :placeholder="tl.key"
                hide-details
                style="max-width: 100px"
              />
            </div>
          </div>
        </div>

        <!-- 高级：上下文窗口 / 费用 / JSON -->
        <UiAccordion class="mt-2">
          <UiAccordionItem
            :title="
              advancedModelChanged(model)
                ? '高级（上下文窗口 / 费用 / JSON）· 未保存'
                : '高级（上下文窗口 / 费用 / JSON）'
            "
          >
            <div class="px-4 pb-4">
              <div class="grid grid-cols-12 gap-4">
                <UiInput
                  v-model.number="model.contextWindow"
                  class="min-w-0 col-span-12 sm:col-span-6"
                  label="上下文窗口"
                  type="number"
                  min="0"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.maxTokens"
                  class="min-w-0 col-span-12 sm:col-span-6"
                  label="最大输出 Token"
                  type="number"
                  min="0"
                  density="comfortable"
                />
              </div>

              <div class="grid grid-cols-12 gap-4 mt-2">
                <UiInput
                  v-model.number="model.cost.input"
                  class="min-w-0 col-span-6 sm:col-span-3"
                  label="费用-输入"
                  type="number"
                  min="0"
                  step="0.01"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.cost.output"
                  class="min-w-0 col-span-6 sm:col-span-3"
                  label="费用-输出"
                  type="number"
                  min="0"
                  step="0.01"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.cost.cacheRead"
                  class="min-w-0 col-span-6 sm:col-span-3"
                  label="费用-缓存读取"
                  type="number"
                  min="0"
                  step="0.01"
                  density="comfortable"
                />
                <UiInput
                  v-model.number="model.cost.cacheWrite"
                  class="min-w-0 col-span-6 sm:col-span-3"
                  label="费用-缓存写入"
                  type="number"
                  min="0"
                  step="0.01"
                  density="comfortable"
                />
              </div>

              <div class="grid grid-cols-12 gap-4 mt-2">
                <div class="min-w-0 col-span-12 md:col-span-6">
                  <JsonPreviewTrigger :data="model.headersText" :title="`${clientLabel} 模型请求头`"
                    ><UiTextarea v-model="model.headersText" label="请求头 JSON" rows="3" auto-grow
                  /></JsonPreviewTrigger>
                </div>
                <div class="min-w-0 col-span-12 md:col-span-6">
                  <JsonPreviewTrigger :data="model.compatText" :title="`${clientLabel} 模型兼容配置`"
                    ><UiTextarea v-model="model.compatText" label="compat JSON" rows="3" auto-grow
                  /></JsonPreviewTrigger>
                </div>
              </div>
            </div>
          </UiAccordionItem>
        </UiAccordion>
      </template>
    </AgentProviderModels>

    <template #footer>
      <div class="provider-save-bar">
        <UiButton color="primary" prepend-icon="mdi-content-save" :loading="savingProvider" @click="emit('save')"
          >保存当前供应商</UiButton
        >
      </div>
    </template>
  </AgentProviderCard>
</template>

<script setup lang="ts">
import AgentCredentialInput from '@/features/clients/components/AgentCredentialInput.vue'
import { computed } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import AgentProviderCard from '@/features/clients/components/AgentProviderCard.vue'
import AgentProviderModels from '@/features/clients/components/AgentProviderModels.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import type { ConversationProtocol } from '@/features/channels'
import ProxyProtocolPicker from '@/features/clients/components/ProxyProtocolPicker.vue'
import type { DirectChannelSelection } from '@/features/clients/utils/directChannel'
import type { ApiTab } from '@/types'
import type { EditableProvider } from '@/features/clients/utils/piAgentDraft'
import { piProtocols } from '@/features/clients/utils/clientProtocols'

const provider = defineModel<EditableProvider | null>('provider', { required: true })
const quickPickType = defineModel<ApiTab | null>('quickPickType', { required: true })
const props = withDefaults(
  defineProps<{
    baseline?: EditableProvider
    defaultBaseUrl: string
    isExistingProvider: boolean
    testing: boolean
    discovering: boolean
    deletingProvider: boolean
    savingProvider: boolean
    thinkingLevelsList: Array<{ key: string; label: string }>
    clientLabel?: string
    apiOptions?: { title: string; value: string; color: string }[]
    oauthOptions?: { title: string; value: string }[]
  }>(),
  {
    clientLabel: 'pi-agent',
    apiOptions: () => piProtocols.options,
    oauthOptions: () => []
  }
)
const emit = defineEmits<{
  test: []
  discover: []
  remove: [localId: string]
  save: []
  'add-model': []
  'remove-model': [index: number]
  'import-models': []
  'select-channel': [selection: DirectChannelSelection]
}>()

const currentProtocol = computed<ConversationProtocol | null>(() => piProtocols.conversationFor(provider.value?.api))

const reasoningOptions = [
  { title: '未设置', value: null },
  { title: '启用思考', value: true },
  { title: '禁用思考', value: false }
]
const advancedChanged = computed(() =>
  (['headersText', 'compatText', 'modelOverridesText'] as const).some(
    key => provider.value?.[key] !== (props.baseline?.[key] ?? '')
  )
)

function advancedModelChanged(model: EditableProvider['models'][number]) {
  const original = props.baseline?.models.find(item => item.localId === model.localId)
  return (
    !original ||
    (['contextWindow', 'maxTokens', 'cost', 'headersText', 'compatText'] as const).some(
      key => JSON.stringify(model[key]) !== JSON.stringify(original[key])
    )
  )
}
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
