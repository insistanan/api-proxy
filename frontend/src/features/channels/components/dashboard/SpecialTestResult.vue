<template>
  <div class="space-y-4">
    <template v-if="result.kind === 'images'">
      <figure v-for="(image, index) in result.images" :key="index" class="space-y-2">
        <button
          type="button"
          class="block w-full cursor-zoom-in rounded-control focus-visible:outline-2 focus-visible:outline-ring"
          :aria-label="`放大生成图片 ${index + 1}`"
          @click="previewImage = image"
        >
          <img
            :src="image.src"
            :alt="image.prompt || `生成图片 ${index + 1}`"
            class="max-h-96 w-full rounded-control border border-border object-contain"
            @error="imageError = '图片加载失败，请检查返回地址是否可访问或图片数据是否完整。'"
          />
        </button>
        <figcaption v-if="image.prompt" class="text-sm text-muted-foreground">{{ image.prompt }}</figcaption>
      </figure>
      <p v-if="imageError" role="alert" class="text-sm text-destructive">{{ imageError }}</p>
    </template>
    <template v-else-if="result.kind === 'embeddings'">
      <p class="text-sm font-medium">
        已返回 {{ result.vectors.length }} 条向量 · {{ result.vectors[0].values.length }} 维
      </p>
      <p v-if="result.similarity !== undefined" class="text-sm text-muted-foreground">
        前两条文本的余弦相似度：{{ result.similarity.toFixed(6) }}
      </p>
      <p v-else-if="result.vectors.length > 1" class="text-sm text-muted-foreground">
        前两条向量包含零向量，无法计算余弦相似度。
      </p>
      <div v-for="vector in result.vectors" :key="vector.index" class="space-y-1">
        <p class="text-xs text-muted-foreground">输入 {{ vector.index + 1 }} · 前 12 个分量</p>
        <code class="block break-all text-xs"
          >{{
            vector.values
              .slice(0, 12)
              .map(value => Number(value.toPrecision(6)))
              .join(', ')
          }}{{ vector.values.length > 12 ? ', …' : '' }}</code
        >
      </div>
    </template>
    <div v-else class="space-y-2">
      <p class="font-semibold">决策结果：{{ result.choice }}</p>
      <p class="text-sm text-muted-foreground">{{ result.label }}</p>
    </div>
    <JsonPreviewTrigger :data="result.raw" label="查看完整响应" />
    <AppDialog
      :model-value="!!previewImage"
      title="生成图片"
      size="xl"
      @update:model-value="
        value => {
          if (!value) previewImage = null
        }
      "
    >
      <img
        v-if="previewImage"
        :src="previewImage.src"
        :alt="previewImage.prompt || '生成图片'"
        class="max-h-[80vh] w-full object-contain"
      />
      <template #actions><UiButton variant="outlined" @click="previewImage = null">返回测试结果</UiButton></template>
    </AppDialog>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { ref, watch } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import type { SpecialTestResult } from '@/features/channels/services/channel-special-test'
const props = defineProps<{ result: SpecialTestResult }>()
const imageError = ref('')
const previewImage = ref<{ src: string; prompt?: string } | null>(null)
watch(
  () => props.result,
  () => {
    imageError.value = ''
    previewImage.value = null
  }
)
</script>
