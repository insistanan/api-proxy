<template>
  <div class="min-w-0 col-span-12">
    <DisclosureSection
      v-model="detailedSections.advanced"
      title="高级选项与备注"
      :description="advancedSummary"
      icon="mdi-tune"
      data-form-section="advanced"
    >
      <div class="grid grid-cols-12 gap-4 pt-3">
        <!-- 官网/控制台（可选） -->
        <UiInput
          v-model="form.website"
          class="min-w-0 col-span-12"
          label="官网/控制台 (可选)"
          placeholder="例如：https://platform.openai.com"
          prepend-inner-icon="mdi-open-in-new"
          density="comfortable"
          type="url"
          :rules="[rules.urlOptional]"
        />

        <!-- 描述 -->
        <UiTextarea v-model="form.description" class="min-w-0 col-span-12" label="描述 (可选)" rows="3" no-resize />

        <div
          v-for="option in visibleSwitches"
          :key="option.key"
          class="min-w-0 col-span-12 flex items-center justify-between"
        >
          <div class="flex items-center gap-2">
            <UiIcon :color="option.color">{{ option.icon }}</UiIcon>
            <div>
              <div class="text-base font-medium">{{ option.title }}</div>
              <div class="text-sm text-muted-foreground mt-1">{{ option.description }}</div>
            </div>
          </div>
          <UiSwitch v-model="form[option.key]" :aria-label="option.label" />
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

const switches = [
  {
    key: 'insecureSkipVerify',
    icon: 'mdi-shield-alert',
    color: 'warning',
    title: '跳过 TLS 证书验证',
    label: '跳过 TLS 证书验证',
    description: '用于受信任的自签名服务，开启后不再校验上游证书。',
    summary: '跳过证书验证'
  },
  {
    key: 'lowQuality',
    icon: 'mdi-speedometer-slow',
    color: 'info',
    title: '低质量渠道',
    label: '使用本地 Token 估算',
    description: '强制本地估算 Token，偏差超过 5% 时使用本地值。',
    summary: '本地估算 Token',
    visible: () => channelType.value !== 'images'
  },
  {
    key: 'ignore429',
    icon: 'mdi-timer-sand',
    color: 'warning',
    title: '无视 429',
    label: '无视 429',
    description: '跳过本渠道的 429 冷却。临时限流时先轮换可用候选，再间隔重试，不限次数。429 仍统计失败，但不触发熔断。',
    summary: '无视 429'
  },
  {
    key: 'temporary',
    icon: 'mdi-timer-sand',
    color: 'warning',
    title: '临时渠道',
    label: '设为临时渠道',
    description: '24 小时后自动弃用，再过 3 天由后台清理。',
    summary: '临时渠道'
  },
  {
    key: 'injectDummyThoughtSignature',
    icon: 'mdi-signature',
    color: 'secondary',
    title: '注入 Dummy Thought Signature',
    label: '注入 Dummy Thought Signature',
    description: '为工具调用补充占位签名，仅用于要求此字段的第三方 API。',
    summary: '注入占位签名',
    visible: () => channelType.value === 'gemini'
  },
  {
    key: 'stripThoughtSignature',
    icon: 'mdi-close-circle',
    color: 'error',
    title: '移除 Thought Signature',
    label: '移除 Thought Signature',
    description: '移除工具调用的签名字段，用于不支持该字段的旧版 API。',
    summary: '移除签名',
    visible: () => channelType.value === 'gemini'
  }
] as const satisfies readonly {
  key: keyof typeof form
  icon: string
  color: string
  title: string
  label: string
  description: string
  summary: string
  visible?: () => boolean
}[]

const visibleSwitches = computed(() => switches.filter(option => !('visible' in option) || option.visible()))
const advancedSummary = computed(() => {
  const items: string[] = visibleSwitches.value.filter(option => form[option.key]).map(option => option.summary)
  if (form.website.trim()) items.push('已填官网')
  if (form.description.trim()) items.push('已填备注')
  return items.length ? items.join(' · ') : '未开启高级选项；可填写官网和备注。'
})
</script>
