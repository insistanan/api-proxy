<template>
  <div class="min-w-0 col-span-12">
    <DisclosureSection v-model="detailedSections.compatibility" title="图片理解与对话" :description="compatibilitySummary" icon="mdi-image-search-outline" data-form-section="compatibility">
      <div class="grid grid-cols-12 gap-4 pt-3">
        <!-- 图片理解能力与图片理解层 -->
        <div class="min-w-0 col-span-12">
          <UiCard variant="outlined" rounded="lg">
            <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center gap-2 p-4 pb-2">
              <UiIcon color="primary">mdi-image-search-outline</UiIcon>
              <span class="text-base font-bold">图片理解</span>
            </div>
            <div class="p-4 pt-2">
              <div class="flex items-center justify-between">
                <div>
                  <div class="text-base font-medium">本渠道支持图片理解</div>
                  <div class="text-sm text-muted-foreground mt-1">图片直接发送给当前模型，也可供其他渠道调用。</div>
                </div>
                <UiSwitch v-model="form.visionCapable" aria-label="本渠道支持图片理解" inset color="primary" hide-details />
              </div>

              <hr class="border-0 border-t border-border my-4" />

              <div class="flex items-center justify-between">
                <div>
                  <div class="text-base font-medium">指定图片理解渠道</div>
                  <div class="text-sm text-muted-foreground mt-1">默认使用公共池；指定后优先使用该渠道，再按公共池和当前分组回退。</div>
                </div>
                <UiSwitch v-model="form.visionLayerEnabled" aria-label="指定图片理解渠道" inset color="secondary" hide-details />
              </div>

              <UiSelect
                v-if="form.visionLayerEnabled"
                v-model="form.visionLayerChannelId"
                class="mt-4"
                label="图片理解渠道 *"
                :items="visionChannelOptions"
                :loading="visionChannelsLoading"
                :disabled="visionChannelOptions.length === 0"
                placeholder="选择一个支持图片理解的渠道"
                prepend-inner-icon="mdi-image-search-outline"
                variant="outlined"
                density="comfortable"
                :error-messages="visionLayerChannelError"
              />

              <UiInput
                v-if="form.visionLayerEnabled"
                v-model="form.visionLayerModel"
                class="mt-4"
                label="图片理解模型（可选）"
                placeholder="留空则原样透传用户请求的模型名"
                prepend-inner-icon="mdi-image-search-outline"
                variant="outlined"
                density="comfortable"
              />
            </div>
          </UiCard>
        </div>

        <!-- 对话与缓存兼容性 -->
        <div class="min-w-0 col-span-12">
          <UiCard variant="outlined" rounded="lg">
            <div class="ui-card-title px-4 pt-4 text-base font-semibold flex items-center gap-2 p-4 pb-2">
              <UiIcon color="primary">mdi-chat-outline</UiIcon>
              <span class="text-base font-bold">对话与缓存</span>
            </div>
            <div class="p-4 pt-2">
              <div class="flex items-center justify-between gap-3">
                <div>
                  <div class="text-base font-medium">不参与对话</div>
                  <div class="text-sm text-muted-foreground mt-1">
                    退出常规对话调度；同时开启图片理解时加入公用图片理解池。
                  </div>
                </div>
                <UiSwitch v-model="form.excludeFromConversation" aria-label="不参与对话调度" inset color="primary" hide-details />
              </div>

              <template v-if="form.serviceType === 'openai' || form.serviceType === 'responses'">
                <hr class="border-0 border-t border-border my-4" />
                <div class="flex items-center justify-between">
                  <div>
                    <div class="text-base font-medium">不支持缓存键</div>
                    <div class="text-sm text-muted-foreground mt-1">移除 prompt_cache_key，用于拒绝此参数的上游。</div>
                  </div>
                  <UiSwitch v-model="form.disablePromptCacheKey" aria-label="上游不支持缓存键" inset color="secondary" hide-details />
                </div>
              </template>
              <template v-if="channelType === 'messages' && form.serviceType === 'openai'">
                <hr class="border-0 border-t border-border my-4" />
                <div class="text-base font-medium mb-2">思考内容兼容</div>
                <p class="text-sm text-muted-foreground mb-3">默认保留上游思考，正文保持原样。</p>
                <UiSwitch
                  v-model="form.reasoningOutputMode"
                  true-value="hide"
                  false-value="preserve"
                  label="隐藏思考"
                  :hint="form.reasoningOutputMode === 'hide' ? '隐藏后客户端无法保存思考；缓存失效时，严格上游可能无法续接历史。' : undefined"
                  :persistent-hint="form.reasoningOutputMode === 'hide'"
                  inset
                  color="secondary"
                />
                <UiSwitch
                  v-model="form.parseEmbeddedReasoning"
                  label="解析正文中的思考标签"
                  hint="仅用于上游通过 <think> 或 <thinking> 标签返回思考的情况。"
                  persistent-hint
                  inset
                  color="secondary"
                />
              </template>
            </div>
          </UiCard>
        </div>
      </div>
    </DisclosureSection>
  </div>
</template>

<script setup lang="ts">
import UiCard from '@/shared/ui/card/Card.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed } from 'vue'
import DisclosureSection from '@/shared/components/layout/DisclosureSection.vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { isConversationProtocol } from '@/features/channels/services/channel-api'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const {
  detailedSections,
  form,
  channelType,
  visionChannelsLoading,
  visionChannelOptions,
  visionLayerChannelError
} = props.editor

// 图片理解与对话缓存只属于对话类入口协议，Embeddings / Decisions 为纯透传。
const supportsConversationFeatures = computed(() =>
  isConversationProtocol(channelType.value)
)

const compatibilitySummary = computed(() => {
  const items = [form.excludeFromConversation ? '不参与对话调度' : '参与对话调度']
  if (form.visionCapable) items.push('支持图片理解')
  if (form.visionLayerEnabled) items.push('指定图片理解渠道')
  if (['openai', 'responses'].includes(form.serviceType) && form.disablePromptCacheKey) items.push('移除缓存键')
  if (channelType.value === 'messages' && form.serviceType === 'openai') {
    if (form.reasoningOutputMode === 'hide') items.push('隐藏思考')
    if (form.parseEmbeddedReasoning) items.push('解析思考标签')
  }
  return items.join(' · ')
})
</script>

<style scoped src="@/features/channels/styles/channel-modal.css"></style>
