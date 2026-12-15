<template>
  <div>
    <UiTextarea
      v-model="quickInput"
      label="粘贴地址和 API 密钥"
      placeholder="每行输入一个 API Key、Base URL 或渠道名称&#10;&#10;示例:&#10;name: 备用 OpenAI 渠道&#10;sk-xxx-your-api-key&#10;https://api.example.com/v1"
      rows="4"
      no-resize
      autofocus
      class="quick-input-textarea"
      @update:model-value="parseQuickInput"
    />

    <p v-if="draftPreset === 'vision'" class="quick-form-note">仅用于共享图片理解池，不参与常规对话调度。</p>
    <p v-if="editor.quickValuesBeforeReturn.value" class="quick-form-note">
      沿用详细配置。重新粘贴会替换对应的地址或密钥。
    </p>
    <p v-if="editor.submitError.value" class="my-2 text-sm text-destructive" role="alert">
      {{ editor.submitError.value }}
    </p>

    <div class="quick-channel-fields">
      <UiInput
        v-if="hasQuickInput || editor.quickValuesBeforeReturn.value"
        v-model="quickChannelName"
        label="渠道名称 (可选)"
        :placeholder="quickPreview.name"
        prepend-inner-icon="mdi-tag"
        density="comfortable"
      />

      <UiSelect
        v-if="draftPreset"
        v-model="form.serviceType"
        label="上游服务类型"
        :items="serviceTypeOptions"
        prepend-inner-icon="mdi-cog"
      />

      <UiSelect
        v-else
        v-model="form.poolId"
        label="渠道分组"
        :items="poolOptions"
        :loading="poolsLoading"
        :error-messages="poolLoadError"
      />

      <UiSelect
        v-if="hasQuickInput && !draftPreset && supportsClientIdentity"
        v-model="form.clientIdentityMode"
        label="客户端身份"
        :items="clientIdentityModeItems"
        :hint="clientIdentityHint"
      />
    </div>

    <!-- 检测状态提示 -->
    <div v-if="channelType === 'images'" class="mt-3 grid gap-3 md:grid-cols-2">
      <ImagesChannelProtocolFields :editor="editor" />
      <ImagesOutputFields :editor="editor" />
      <p v-if="imageError" role="alert" class="text-sm text-destructive md:col-span-2">{{ imageError }}</p>
    </div>
    <section
      v-if="hasQuickInput || editor.quickValuesBeforeReturn.value"
      class="mt-4 space-y-2 border-t border-border pt-3 text-sm"
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <strong>{{ channelTypeLabel }} 入口 → {{ upstreamLabel }} 上游</strong>
        <UiSwitch v-model="autoCompleteUrl" label="自动补全请求地址" />
      </div>
      <p role="status" class="text-sm" :class="editor.isQuickFormValid.value ? 'text-success' : 'text-destructive'">
        {{ quickPreview.urls.length ? quickPreview.urls.length + ' 个地址' : '缺少有效地址' }}
        · {{ quickPreview.keyCount ? quickPreview.keyCount + ' 个密钥' : '缺少 API 密钥' }}
        <span v-if="!quickPreview.name"> · 请填写渠道名称</span>
      </p>
      <template v-if="quickPreview.urls.length">
        <h3 class="text-xs text-muted-foreground">最终请求地址</h3>
        <p
          v-for="(url, index) in form.useFullUrl ? quickPreview.urls : endpointPreviews"
          :key="index"
          class="break-all font-mono text-xs"
        >
          {{ url }}
        </p>
      </template>
    </section>
  </div>
</template>

<script setup lang="ts">
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed } from 'vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { findNavigation } from '@/router/navigation'
import ImagesChannelProtocolFields from '@/features/channels/components/form/ImagesChannelProtocolFields.vue'
import ImagesOutputFields from '@/features/channels/components/form/ImagesOutputFields.vue'
import { validateImagesOutputSettings } from '@/features/channels/utils/imagesChannelProtocol'
import { buildEndpointPreviews } from '@/features/channels/utils/upstreamEndpointPreview'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const {
  draftPreset,
  parseQuickInput,
  quickServiceType,
  supportsClientIdentity,
  clientIdentityModeItems,
  clientIdentityHint,
  serviceTypeOptions,
  autoCompleteUrl,
  quickInput,
  quickChannelName,
  quickPreview,
  form,
  poolOptions,
  poolsLoading,
  poolLoadError,
  imagesProtocolLabel,
  channelType
} = props.editor

const imageError = computed(() =>
  form.serviceType === 'responses' && !form.responsesModel.trim()
    ? '请填写支持图片生成的 Responses 主模型'
    : validateImagesOutputSettings(form)
)
const hasQuickInput = computed(() => quickInput.value.trim().length > 0)
const channelTypeLabel = computed(() => findNavigation(`/channels/${channelType.value}`)?.label)
const upstreamLabel = computed(() =>
  channelType.value === 'images'
    ? imagesProtocolLabel(quickServiceType.value)
    : serviceTypeOptions.value.find(option => option.value === quickServiceType.value)?.title || quickServiceType.value
)
// 快速模式同样预览网关补全后的最终地址，帮助核对 BaseURL 是否多写或少写版本号。
const endpointPreviews = computed(() =>
  buildEndpointPreviews({
    baseUrls: quickPreview.value.urls,
    channelType: channelType.value,
    serviceType: quickServiceType.value,
    model: form.defaultModel,
    useFullUrl: form.useFullUrl
  })
)
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
