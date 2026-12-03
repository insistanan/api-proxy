<template>
  <div class="min-w-0 col-span-12">
    <DisclosureSection v-model="detailedSections.advanced" title="高级选项与备注" :description="advancedSummary" icon="mdi-tune" data-form-section="advanced">
      <div class="grid grid-cols-12 gap-4 pt-3">
        <!-- 官网/控制台（可选） -->
        <div class="min-w-0 col-span-12">
          <UiInput
            v-model="form.website"
            label="官网/控制台 (可选)"
            placeholder="例如：https://platform.openai.com"
            prepend-inner-icon="mdi-open-in-new"
            variant="outlined"
            density="comfortable"
            type="url"
            :rules="[rules.urlOptional]"
          />
        </div>

        <!-- 描述 -->
        <div class="min-w-0 col-span-12">
          <UiTextarea
            v-model="form.description"
            label="描述 (可选)"
            prepend-inner-icon="mdi-text"
            variant="outlined"
            density="comfortable"
            rows="3"
            no-resize
          />
        </div>

        <!-- 跳过 TLS 证书验证 -->
        <div class="min-w-0 col-span-12">
          <div class="flex items-center justify-between">
            <div class="flex items-center gap-2">
              <UiIcon color="warning">mdi-shield-alert</UiIcon>
              <div>
                <div class="text-base font-medium">跳过 TLS 证书验证</div>
                <div class="text-sm text-muted-foreground mt-1">用于受信任的自签名服务，开启后不再校验上游证书。</div>
              </div>
            </div>
            <UiSwitch v-model="form.insecureSkipVerify" aria-label="跳过 TLS 证书验证" inset color="warning" hide-details />
          </div>
        </div>

        <!-- 低质量渠道标记 -->
        <div v-if="channelType !== 'images'" class="min-w-0 col-span-12">
          <div class="flex items-center justify-between">
            <div class="flex items-center gap-2">
              <UiIcon color="info">mdi-speedometer-slow</UiIcon>
              <div>
                <div class="text-base font-medium">低质量渠道</div>
                <div class="text-sm text-muted-foreground mt-1">强制本地估算 Token，偏差超过 5% 时使用本地值。</div>
              </div>
            </div>
            <UiSwitch v-model="form.lowQuality" aria-label="使用本地 Token 估算" inset color="info" hide-details />
          </div>
        </div>

        <!-- 临时渠道标记 -->
        <div class="min-w-0 col-span-12">
          <div class="flex items-center justify-between">
            <div class="flex items-center gap-2">
              <UiIcon color="warning">mdi-timer-sand</UiIcon>
              <div>
                <div class="text-base font-medium">临时渠道</div>
                <div class="text-sm text-muted-foreground mt-1">24 小时后自动弃用，再过 3 天由后台清理。</div>
              </div>
            </div>
            <UiSwitch v-model="form.temporary" aria-label="设为临时渠道" inset color="warning" hide-details />
          </div>
        </div>

        <!-- 注入 Dummy Thought Signature（仅 Gemini 渠道显示） -->
        <div v-if="channelType === 'gemini'" class="min-w-0 col-span-12">
          <div class="flex items-center justify-between">
            <div class="flex items-center gap-2">
              <UiIcon color="secondary">mdi-signature</UiIcon>
              <div>
                <div class="text-base font-medium">注入 Dummy Thought Signature</div>
                <div class="text-sm text-muted-foreground mt-1">为工具调用补充占位签名，仅用于要求此字段的第三方 API。</div>
              </div>
            </div>
            <UiSwitch v-model="form.injectDummyThoughtSignature" aria-label="注入 Dummy Thought Signature" inset color="secondary" hide-details />
          </div>
        </div>

        <!-- 移除 Thought Signature（仅 Gemini 渠道显示） -->
        <div v-if="channelType === 'gemini'" class="min-w-0 col-span-12">
          <div class="flex items-center justify-between">
            <div class="flex items-center gap-2">
              <UiIcon color="error">mdi-close-circle</UiIcon>
              <div>
                <div class="text-base font-medium">移除 Thought Signature</div>
                <div class="text-sm text-muted-foreground mt-1">移除工具调用的签名字段，用于不支持该字段的旧版 API。</div>
              </div>
            </div>
            <UiSwitch v-model="form.stripThoughtSignature" aria-label="移除 Thought Signature" inset color="error" hide-details />
          </div>
        </div>
      </div>
    </DisclosureSection>
  </div>
</template>

<script setup lang="ts">
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { computed } from 'vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { detailedSections, form, channelType, rules } = props.editor

const advancedSummary = computed(() => {
  const items: string[] = []
  if (form.insecureSkipVerify) items.push('跳过证书验证')
  if (channelType.value !== 'images' && form.lowQuality) items.push('本地估算 Token')
  if (form.temporary) items.push('临时渠道')
  if (channelType.value === 'gemini') {
    if (form.injectDummyThoughtSignature) items.push('注入占位签名')
    if (form.stripThoughtSignature) items.push('移除签名')
  }
  if (form.website.trim()) items.push('已填官网')
  if (form.description.trim()) items.push('已填备注')
  return items.length ? items.join(' · ') : '未开启高级选项；可填写官网和备注。'
})
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
