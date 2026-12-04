<template>
<UiForm ref="formRef" @submit.prevent="handleSubmit">
  <UiAlert v-if="submitError" type="error" variant="tonal" class="mb-4" role="alert">{{ submitError }}</UiAlert>
  <UiAlert v-if="mappingTargetChannelsError" type="error" variant="tonal" class="mb-4" role="alert">{{ mappingTargetChannelsError }}</UiAlert>
  <div class="grid grid-cols-12 gap-4">
    <div class="min-w-0 col-span-12" >
      <div class="form-section-heading">
        <h3>连接信息</h3>
        <p>客户端接入地址与凭据；上游服务类型决定网关的对接方式。</p>
      </div>
    </div>    <!-- 基本信息 -->
    <div class="min-w-0 col-span-12 md:col-span-6"  >
      <UiInput
        v-model="form.name"
        label="渠道名称"
        placeholder="例如：GPT-4 渠道"
        prepend-inner-icon="mdi-tag"
        variant="outlined"
        density="comfortable"
        :rules="[rules.required]"
        required
      />
    </div>

    <div class="min-w-0 col-span-12 md:col-span-6"  >
      <ImagesChannelProtocolFields
        v-if="channelType === 'images'"
        v-model:service-type="form.serviceType"
        v-model:responses-model="form.responsesModel"
        :model-options="targetModelOptions"
        :models-loading="fetchingModels"
        :models-error="fetchModelsError"
        @fetch-models="handleFetchModels('')"
      />
      <UiSelect
        v-else
        v-model="form.serviceType"
        label="上游服务类型 *"
        :items="serviceTypeOptions"
        prepend-inner-icon="mdi-cog"
        variant="outlined"
        density="comfortable"
        :rules="[rules.required]"
        required
      />
    </div>

    <!-- 基础URL -->
    <div class="min-w-0 col-span-12" >
      <div class="flex items-center justify-between flex-wrap gap-2 mb-2">
        <div class="flex min-w-0 flex-1 items-center gap-3">
          <span class="text-sm font-medium shrink-0">请求地址</span>
          <code
            v-if="endpointPreviewSummary"
            class="min-w-0 truncate text-xs text-muted-foreground"
            :title="endpointPreviews.join('\n')"
          >{{ endpointPreviewSummary }}</code>
        </div>
        <UiSwitch
          v-model="autoCompleteUrl"
          label="自动补全请求地址"
          color="primary"
          density="compact"
          inset
          hide-details
          class="grow-0"
        />
      </div>
      <UiTextarea
        v-model="baseUrlsText"
        :label="form.useFullUrl ? '完整请求地址 *' : '基础URL *'"
        :placeholder="form.useFullUrl ? '每行一个完整请求地址，包含接口路径和所需查询参数' : '每行一个 URL，支持多个 BaseURL\n例如：https://api.openai.com/v1'"
        prepend-inner-icon="mdi-web"
        variant="outlined"
        density="compact"
        :rows="baseUrlRows"
        no-resize
        :rules="[rules.required, rules.baseUrls]"
        required
        hide-details="auto"
      />
      <div class="text-xs text-muted-foreground mt-1.5">{{ form.useFullUrl ? '按填写的完整地址请求，不再追加版本号或接口路径。' : '填写上游基础地址，每行一个；网关自动补全对应接口路径。' }}</div>
      <div v-if="endpointPreviews.length > 1" class="mt-1 flex flex-col gap-1">
        <div v-for="url in endpointPreviews" :key="url" class="break-all text-xs text-muted-foreground">{{ url }}</div>
      </div>

    </div>

    <div class="min-w-0 col-span-12" >
      <ChannelApiKeysFields :editor="editor" />
    </div>

    <div class="min-w-0 col-span-12" >
      <div class="form-section-heading">
        <h3>模型与路由</h3>
        <p>{{ channelType === 'chat' ? '默认模型可覆盖客户端请求；留空则保留原模型。' : '把客户端模型名映射到上游模型。' }}</p>
      </div>
    </div>
    <UiAlert v-if="modelSuggestionsError" type="warning" variant="tonal" class="col-span-12" role="status">
      读取模型建议失败：{{ modelSuggestionsError }}
    </UiAlert>

    <!-- 渠道状态（仅编辑时显示） -->
    <div v-if="isEditing" class="min-w-0 col-span-12" >
      <UiSelect
        v-model="form.status"
        label="渠道状态"
        :items="channelStatusOptions"
        variant="outlined"
        density="comfortable"
      />
    </div>

    <!-- 渠道分组 -->
    <div :class="supportsConversationFeatures || channelType === 'embeddings' ? 'md:col-span-6' : ''" class="min-w-0 col-span-12" >
      <UiSelect
        v-model="form.poolId"
        label="渠道分组"
        :items="poolOptions"
        :loading="poolsLoading"
        :error-messages="poolLoadError"
        variant="outlined"
        density="comfortable"
      />
    </div>

    <div v-if="supportsConversationFeatures" class="min-w-0 col-span-12 md:col-span-6">
      <UiSelect
        v-model="form.reasoningEffort"
        label="思考控制"
        :items="reasoningEffortItems"
        variant="outlined"
        density="comfortable"
        :hint="reasoningEffortHint"
        persistent-hint
      />
    </div>

    <div v-if="channelType === 'images'" class="min-w-0 col-span-12"  :data-form-error="!!imagesOutputError" tabindex="-1">
      <ImagesOutputFields
        v-model:output-format="form.imagesOutputFormat"
        v-model:frame-count="form.imagesFrameCount"
        v-model:frame-duration-ms="form.imagesFrameDurationMs"
        :service-type="form.serviceType"
      />
      <div v-if="imagesOutputError" class="text-destructive text-xs mt-2" role="alert">{{ imagesOutputError }}</div>
    </div>

    <!-- Embeddings 输出维度：覆盖请求体中的 dimensions，0 表示不覆盖 -->
    <div v-if="channelType === 'embeddings'" class="min-w-0 col-span-12 md:col-span-6"  >
      <UiInput
        v-model="form.embeddingsDimensions"
        label="输出维度 *"
        type="number"
        min="0"
        step="1"
        hint="覆盖请求中的 dimensions，需与上游模型支持的维度一致；0 表示不覆盖"
        persistent-hint
        variant="outlined"
        density="comfortable"
        :rules="[rules.embeddingsDimensions]"
      />
    </div>

    <!-- Chat 默认模型 -->
    <div v-if="channelType === 'chat' && form.serviceType" class="min-w-0 col-span-12" >
      <UiCard variant="outlined" rounded="lg">
        <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center justify-between p-4 pb-2">
          <div class="flex items-center gap-2">
            <UiIcon color="primary">mdi-format-list-bulleted</UiIcon>
            <span class="text-base font-bold">默认模型 (可选)</span>
          </div>
          <UiBadge size="small" color="secondary" variant="tonal"> 覆盖请求模型 </UiBadge>
        </div>

        <div class="p-4 pt-2">
          <!-- 设置默认模型后，Chat 请求会使用该模型；未设置时保留客户端传入的模型。
               上游模型列表的探测由父级编辑器负责。 -->
          <UiSelect
            v-model="form.defaultModel"
            searchable
            creatable
            label="默认模型"
            placeholder="选择或输入默认模型名"
            :items="chatModelOptions"
            item-title="title"
            item-value="value"
            :return-object="false"
            :loading="fetchingModels"
            variant="outlined"
            density="comfortable"
            clearable
            @focus="handleFetchModels('')"
          />
          <div v-if="fetchModelsError" class="text-destructive text-xs mt-2">
            {{ fetchModelsError }}
          </div>
        </div>
      </UiCard>
    </div>

    <!-- 模型重定向配置 -->
    <div v-if="form.serviceType && channelType !== 'chat'" class="min-w-0 col-span-12" >
      <ModelMappingEditor
        v-model="form.modelMapping"
        v-model:order-value="form.modelMappingOrder"
        v-model:channel-value="form.modelMappingChannels"
        :model-suggestions="configuredModelOptions"
        :target-models-by-channel="targetModelsByChannel"
        :target-channel-options="targetChannelOptions"
        :image-mode="channelType === 'images'"
        @fetch-models="handleFetchModels"
      />
    </div>

    <div v-if="channelType === 'images'" class="min-w-0 col-span-12" >
      <div class="flex items-center justify-between">
        <div class="flex items-center gap-2">
          <UiIcon color="primary">mdi-lightning-bolt</UiIcon>
          <div>
            <div class="text-base font-medium">强制非流式</div>
            <div class="text-sm text-muted-foreground mt-1">上游一次性生成完整图片；客户端请求 SSE 时返回一条完成事件。</div>
          </div>
        </div>
        <UiSwitch
          :model-value="form.imagesForceNonStream || isNativeSpecialOutput"
          aria-label="图片生成使用非流式请求"
          :disabled="isNativeSpecialOutput"
          inset
          color="primary"
          hide-details
          @update:model-value="form.imagesForceNonStream = Boolean($event)"
        />
      </div>
    </div>

    <ChannelImagesExtraParams v-if="channelType === 'images'" :editor="editor" />

    <div class="min-w-0 col-span-12" >
      <DisclosureSection v-model="detailedSections.connection" title="调度与容量" :description="connectionSummary" icon="mdi-speedometer" data-form-section="connection">
        <div class="grid grid-cols-12 gap-4 pt-3">
          <div class="min-w-0 col-span-12 md:col-span-6">
            <UiInput
              v-model="form.maxBranchConcurrency"
              label="渠道分支并发上限 *"
              type="number"
              min="1"
              step="1"
              hint="默认 3；同分支重复请求只计一次。"
              persistent-hint
              :rules="[rules.maxBranchConcurrency]"
            />
          </div>
          <!-- 并发按 URL、上游协议和 Key 共享最小上限，默认 5，FIFO 最多排队 3 个、等待 10 秒。 -->
          <div class="min-w-0 col-span-12 md:col-span-6"  >
            <UiInput
              v-model="form.maxConcurrency"
              label="上游请求并发上限 *"
              type="number"
              min="1"
              step="1"
              hint="同地址、同协议、同密钥共享上限。"
              persistent-hint
              variant="outlined"
              density="comfortable"
              :rules="[rules.maxConcurrency]"
            />
          </div>

          <div v-if="channel?.effectiveConcurrency?.length" class="min-w-0 col-span-12" >
            <details class="text-sm">
              <summary class="text-primary" style="cursor: pointer">已保存配置的生效并发</summary>
              <div class="text-xs text-muted-foreground mt-2">
                相同地址、上游协议和 Key 共用最小并发上限；保存修改后重新计算。
              </div>
              <div
                v-for="limit in channel.effectiveConcurrency"
                :key="`${limit.baseUrl}:${limit.protocol}:${limit.keyIndex}`"
                class="text-sm mt-1"
                style="overflow-wrap: anywhere"
              >
                {{ limit.baseUrl }} · {{ limit.protocol }} · Key {{ limit.keyIndex + 1 }}：{{ limit.maxConcurrency }} 并发
              </div>
            </details>
          </div>

          <!-- 缓存保活与并发同属调度策略，收在同一个分区里。 -->
          <div v-if="supportsCacheKeepalive(channelType, form.serviceType) && !channel?.builtinProvider" class="min-w-0 col-span-12">
            <ChannelCacheKeepaliveFields v-model="form.cacheKeepalive" :service-type="form.serviceType" :channel-id="isEditing ? channel?.id : undefined" />
          </div>
        </div>
      </DisclosureSection>
    </div>

    <!-- 客户端身份与出站代理：只在需要伪装或独立代理时调整。 -->
    <div class="min-w-0 col-span-12">
      <DisclosureSection v-model="detailedSections.identity" title="客户端身份与出站代理" :description="identitySummary" icon="mdi-shield-lock" data-form-section="identity">
        <div class="grid grid-cols-12 gap-4 pt-3">
          <div v-if="supportsClientIdentity" class="min-w-0 col-span-12 md:col-span-6">
            <UiSelect
              v-model="form.clientIdentityMode"
              label="客户端身份"
              :items="clientIdentityModeItems"
              :hint="clientIdentityHint"
              persistent-hint
              variant="outlined"
              density="comfortable"
            />
          </div>

          <!-- 出站代理策略 -->
          <div class="min-w-0 col-span-12 md:col-span-6"  >
            <UiSelect
              v-model="form.proxyMode"
              label="出站代理"
              :items="proxyModeOptions"
              prepend-inner-icon="mdi-web"
              variant="outlined"
              density="comfortable"
              @update:model-value="handleProxyModeChange"
            />
          </div>

          <div v-if="form.proxyMode === 'custom'" class="min-w-0 col-span-12 md:col-span-6"  >
            <UiInput
              v-model="form.proxyUrl"
              label="独立代理地址 *"
              placeholder="http://localhost:7897"
              prepend-inner-icon="mdi-web"
              variant="outlined"
              density="comfortable"
              autocomplete="off"
              spellcheck="false"
              :rules="[rules.proxyUrl]"
            />
          </div>
        </div>
      </DisclosureSection>
    </div>
    <ChannelConversationSection v-if="supportsConversationFeatures" :editor="editor" />
    <ChannelAdvancedSection :editor="editor" />
  </div>
</UiForm>
</template>

<script setup lang="ts">
import UiCard from '@/shared/ui/card/Card.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed } from 'vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import ChannelApiKeysFields from '@/features/channels/components/form/ChannelApiKeysFields.vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import ModelMappingEditor from '@/features/channels/components/form/ModelMappingEditor.vue'
import ImagesChannelProtocolFields from '@/features/channels/components/form/ImagesChannelProtocolFields.vue'
import ImagesOutputFields from '@/features/channels/components/form/ImagesOutputFields.vue'
import ChannelCacheKeepaliveFields from '@/features/channels/components/form/ChannelCacheKeepaliveFields.vue'
import ChannelConversationSection from '@/features/channels/components/form/ChannelConversationSection.vue'
import ChannelAdvancedSection from '@/features/channels/components/form/ChannelAdvancedSection.vue'
import ChannelImagesExtraParams from '@/features/channels/components/form/ChannelImagesExtraParams.vue'
import { supportsCacheKeepalive } from '@/features/channels/utils/cacheKeepalive'
import { buildEndpointPreviews } from '@/features/channels/utils/upstreamEndpointPreview'
import { isConversationProtocol } from '@/features/channels/services/channel-api'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const {
  formRef,
  detailedSections,
  submitError,
  serviceTypeOptions,
  configuredModelOptions,
  modelSuggestionsError,
  autoCompleteUrl,
  imagesOutputError,
  isNativeSpecialOutput,
  channelStatusOptions,
  proxyModeOptions,
  handleProxyModeChange,
  baseUrlsText,
  rules,
  isEditing,
  poolsLoading,
  poolLoadError,
  poolOptions,
  handleSubmit,
  form,
  targetModelOptions,
  fetchingModels,
  fetchModelsError,
  targetChannelOptions,
  mappingTargetChannelsError,
  targetModelsByChannel,
  handleFetchModels,
  channelType,
  channel,
  supportsClientIdentity,
  clientIdentityModeItems,
  clientIdentityHint
} = props.editor

const baseUrlRows = computed(() => {
  const lines = (baseUrlsText.value || '').split('\n').length
  return Math.min(4, Math.max(1, lines))
})

const chatModelOptions = computed(() => {
  const discovered = targetModelOptions.value
  const names = new Set(discovered.map(option => option.value))
  return [...discovered, ...configuredModelOptions.value.filter(option => !names.has(option.value))]
})

// 图片理解与对话缓存只属于对话类入口协议，Embeddings / Decisions 为纯透传。
const supportsConversationFeatures = computed(() =>
  isConversationProtocol(channelType.value)
)
const reasoningEffortItems = [
  { title: '跟随请求', value: 'inherit' },
  { title: '自动（模型默认）', value: 'auto' },
  { title: '关闭', value: 'none' },
  { title: 'low', value: 'low' },
  { title: 'high', value: 'high' },
  { title: 'xhigh', value: 'xhigh' },
  { title: 'max', value: 'max' }
]
const reasoningEffortHint = computed(() => {
  switch (form.reasoningEffort) {
    case 'inherit': return '按客户端请求决定是否思考。'
    case 'auto': return '不发送思考参数，由上游模型决定。'
    case 'none': return '向上游发送关闭参数；模型须支持关闭。'
    default:
      return form.serviceType === 'gemini'
        ? '覆盖请求等级。Gemini 2.5 的 xhigh 和 max 均为 16384 tokens。'
        : '覆盖请求等级；模型须支持所选等级。'
  }
})

// 自动补全开启时展示网关实际请求的最终地址，规则与后端 URL 拼接一致。
const endpointPreviews = computed(() => buildEndpointPreviews({
  baseUrls: baseUrlsText.value.split('\n'),
  channelType: channelType.value,
  serviceType: form.serviceType,
  model: form.defaultModel,
  useFullUrl: form.useFullUrl
}))
const endpointPreviewSummary = computed(() => endpointPreviews.value.length > 1
  ? `${endpointPreviews.value.length} 个最终地址`
  : endpointPreviews.value[0] ?? '')

// 摘要读取当前草稿，让收起的分区仍能表达已选择的策略，不额外维护状态。
const connectionSummary = computed(() => {
  const keepalive = form.cacheKeepalive.enabled ? '缓存保活开启' : undefined
  return [`分支上限 ${form.maxBranchConcurrency}`, `请求上限 ${form.maxConcurrency}`, keepalive].filter(Boolean).join(' · ')
})
const identitySummary = computed(() => {
  const proxy = proxyModeOptions.find(option => option.value === form.proxyMode)?.title
  const identity = supportsClientIdentity.value
    ? clientIdentityModeItems.value.find(option => option.value === form.clientIdentityMode)?.title
    : undefined
  return [`身份：${identity ?? '不适用'}`, proxy ? `代理：${proxy}` : undefined].filter(Boolean).join(' · ')
})
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
