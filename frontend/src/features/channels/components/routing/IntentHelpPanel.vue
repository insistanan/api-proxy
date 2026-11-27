<template>
  <UiAccordionItem title="使用说明">
    <div class="intent-help px-4 pt-3 pb-4">
      <dl class="intent-help-modes">
        <div v-for="mode in simpleModes" :key="mode.value">
          <dt>{{ mode.title }}</dt>
          <dd>{{ mode.description }}</dd>
        </div>
      </dl>
      <p>混合模式按所选顺序识别，可靠命中后停止；未识别时继续，调用失败按高级设置处理。</p>
      <p>
        为分组选择任务后即可参与匹配，默认接受所有难度。多个分组均满足时按分组顺序选择；启用反馈后还会参考反馈与相对成本。
      </p>
      <p>
        意图分流命中时优先选择目标分组，客户端请求模型仍用于渠道内模型映射。人工固定、会话驻留和工具续轮保护优先。关闭意图分流后沿用原路由。
      </p>
      <p>
        向量匹配使用同一套模型配置计算请求与数据集样本。模型、渠道、版本或前缀变更后，需重新构建并发布索引。内置样本可在数据集页面查看和编辑。
      </p>
      <p>
        测试仅预览当前草稿中的候选分组与模型映射，不调用任务模型，也不模拟会话固定、健康检查或故障转移。实际路由可在最近记录中查看，满意度反馈不会自动训练模型。
      </p>
    </div>
  </UiAccordionItem>
</template>
<script setup lang="ts">
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import { simpleModes } from '@/features/channels/composables/useIntentRecognition'
</script>
<style scoped>
@reference "@/styles/index.css";

.intent-help {
  @apply grid gap-3 text-xs leading-6 text-muted-foreground;
}
.intent-help-modes {
  @apply grid gap-2;
}
.intent-help-modes > div {
  @apply grid [grid-template-columns:5rem_minmax(0,_1fr)] gap-3;
}
.intent-help dt {
  @apply font-medium text-foreground;
}
</style>
