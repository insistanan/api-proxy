<template>
  <section aria-labelledby="gateway-settings-title">
    <div class="section-heading">
      <h2 id="gateway-settings-title" class="text-lg font-bold">请求与日志</h2>
      <UiButton
        type="button"
        variant="outlined"
        color="error"
        prepend-icon="mdi-delete"
        :loading="logs.purging"
        @click="confirmClearLogs"
      >
        清空日志
      </UiButton>
    </div>
    <LogStorageStatus />
    <UiAlert v-if="logs.compactionError" type="warning" class="mb-4">
      日志已删除，空间回收未完成：{{ logs.compactionError }}
      <UiButton variant="text" :loading="logs.purging" @click="logs.retryCompaction">仅重试压缩</UiButton>
    </UiAlert>
    <UiAlert v-if="purgeNotice" :type="purgeNotice.type" class="mb-4" role="status">
      {{ purgeNotice.message }}
    </UiAlert>
    <UiForm v-if="gateway" ref="gatewayFormRef" @submit.prevent="saveGatewaySettings">
      <h3 class="mb-3 text-base font-semibold">请求与连接</h3>
      <UiAccordion class="mb-5">
        <UiAccordionItem :title="requestDirty ? '超时、请求大小与跨域访问 · 未保存' : '超时、请求大小与跨域访问'">
          <div class="px-4 pb-4">
            <div class="grid grid-cols-12 gap-4">
              <div v-for="field in gatewayNumberFields" :key="field.key" class="min-w-0 col-span-12 md:col-span-6">
                <UiInput
                  v-model.number="gateway[field.key]"
                  :label="field.label"
                  type="number"
                  :min="field.allowZero ? 0 : field.min"
                  :max="field.max"
                  :rules="[fieldRule(field)]"
                  density="comfortable"
                />
                <p v-if="field.key === 'highReasoningHeaderTimeout'" class="mt-1 text-sm">
                  仅当发往上游的对话请求明确使用 high、xhigh、max 或对应推理预算时，才延长上传后的等待时间。 填 0
                  沿用普通值，填 30–900 秒时取两者较大值。延长后若等待响应头超时，网关不会自动重发。
                  非流式请求仍受整体超时限制。要等待 600 秒，请将整体超时设为大于 600000
                  毫秒，并为上传和读取响应留出时间。
                </p>
              </div>
            </div>
            <UiSwitch v-model="gateway.enableCORS" label="允许跨域访问" />
            <UiInput
              v-model="gateway.corsOrigin"
              label="允许的跨域来源"
              hint="填写 * 或完整来源，例如 https://example.com"
              :rules="[nonEmptyHeaderRule]"
              density="comfortable"
            />
          </div>
        </UiAccordionItem>
      </UiAccordion>
      <h3 class="mb-3 text-base font-semibold">日志采集</h3>
      <UiSelect
        v-model="gateway.logCaptureMode"
        :items="[
          { title: '受限正文', value: 'bounded' },
          { title: '仅元数据', value: 'metadata' }
        ]"
        label="采集档位"
        hint="仅元数据保留调用结果，不保存新请求的正文、头部或任务预览。"
      />
      <SettingRow
        v-if="gateway.logCaptureMode === 'bounded'"
        v-model="gateway.enableRequestLogs"
        class="mt-4"
        title="记录请求正文"
        description="用于排查请求问题；关闭后不再记录新的请求正文。"
        switch-label="记录请求正文"
      />
      <SettingRow
        v-if="gateway.logCaptureMode === 'bounded'"
        v-model="gateway.enableResponseLogs"
        title="记录响应正文"
        description="用于排查上游响应；关闭后不再记录新的响应正文。"
        switch-label="记录响应正文"
      />
      <UiAccordion class="mt-5">
        <UiAccordionItem :title="storageDirty ? '存储 · 日志保留与容量 · 未保存' : '存储 · 日志保留与容量'">
          <div class="px-4 pb-4">
            <div class="grid gap-4 md:grid-cols-2">
              <UiInput
                v-model.number="gateway.logBodyLimitKB"
                label="单条正文上限（KiB）"
                type="number"
                min="16"
                max="1024"
                :rules="[integerRangeRule(16, 1024)]"
                :disabled="gateway.logCaptureMode === 'metadata'"
                hint="超过上限的正文只保存省略说明。"
                persistent-hint
              />
              <UiInput
                v-model.number="gateway.logRetentionDays"
                label="日志保留天数"
                type="number"
                min="1"
                max="365"
                :rules="[integerRangeRule(1, 365)]"
                hint="运行日志、调用摘要与正文统一保留；缩短后，下次自动清理会删除过期记录。"
                persistent-hint
              />
              <UiInput
                v-model.number="gateway.logBudgetMB"
                label="日志占用预算（MiB，0 为不限）"
                type="number"
                min="0"
                max="1048576"
                :rules="[logBudgetRule]"
                hint="超过预算时，新请求只保存元数据；占用降到预算的 90% 后恢复。"
                persistent-hint
              />
              <UiInput
                v-model.number="gateway.metricsRetentionDays"
                label="指标保留天数"
                type="number"
                min="3"
                max="30"
                :rules="[integerRangeRule(3, 30)]"
                hint="指标独立清理。缩短后，下次清理会删除更早的指标。"
                persistent-hint
              />
            </div>
          </div>
        </UiAccordionItem>
      </UiAccordion>
      <UiAlert v-if="gatewayNotice" :type="gatewayNotice.type" class="mt-5">
        {{ gatewayNotice.message }}
      </UiAlert>
      <SettingsSaveAction type="submit" :loading="saving" :disabled="!gatewayDirty"
        >保存请求与日志设置</SettingsSaveAction
      >
    </UiForm>
    <ConfirmDialog v-bind="confirmDialog" />
  </section>
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAccordion from '@/shared/ui/disclosure/Accordion.vue'
import UiAccordionItem from '@/shared/ui/disclosure/AccordionItem.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { ref } from 'vue'
import type { useGatewaySettings } from '@/features/settings/composables/useGatewaySettings'
import type { SettingsNotice } from '@/features/settings/composables/types'
import { LogStorageStatus, useLogsStore } from '@/features/observability'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { formatNumber } from '@/shared/utils/format'

const props = defineProps<{ editor: ReturnType<typeof useGatewaySettings> }>()
const {
  gatewayFormRef,
  gateway,
  gatewayNotice,
  gatewayDirty,
  requestDirty,
  storageDirty,
  gatewayNumberFields,
  integerRangeRule,
  fieldRule,
  logBudgetRule,
  nonEmptyHeaderRule,
  saveGatewaySettings,
  saving
} = props.editor

const logs = useLogsStore()
const purgeNotice = ref<SettingsNotice>(null)
const { askConfirm, dialog: confirmDialog } = useConfirm()

function confirmClearLogs() {
  if (logs.purging) return
  askConfirm({
    title: '清空全部日志？',
    message: '将删除现有的运行日志、请求记录、请求与响应正文，无法恢复。以后产生的日志仍会按当前设置记录。',
    confirmText: '清空全部',
    action: async () => {
      purgeNotice.value = null
      try {
        const total = await logs.purgeLogs({ scope: 'all' })
        purgeNotice.value = { type: 'success', message: `已清理 ${formatNumber(total)} 条日志记录。` }
      } catch (error) {
        purgeNotice.value = {
          type: 'error',
          message: error instanceof Error ? error.message : '清空日志失败，请查看存储状态。'
        }
      }
    }
  })
}
</script>
