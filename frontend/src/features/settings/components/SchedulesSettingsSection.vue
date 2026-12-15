<template>
  <section aria-labelledby="schedules-settings-title">
    <div class="section-heading">
      <div>
        <h2 id="schedules-settings-title" class="text-lg font-bold">定时任务</h2>
        <p class="text-sm text-muted-foreground">
          按任务设置检测、维护和清理频率。日志与指标的保留期限在“请求与日志”中设置。
        </p>
      </div>
    </div>
    <UiAlert v-if="editor.error.value" type="error" class="mb-4">{{ editor.error.value }}</UiAlert>
    <UiAlert v-if="editor.notice.value" :type="editor.notice.value.type" class="mb-4">{{
      editor.notice.value.message
    }}</UiAlert>
    <UiButton v-if="!editor.loaded.value && !editor.loading.value" variant="tonal" @click="editor.load"
      >加载定时配置</UiButton
    >
    <p v-else-if="editor.loading.value" class="text-sm text-muted-foreground">正在加载定时配置…</p>
    <div v-else-if="form" class="space-y-6">
      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="fingerprint-schedule-title">
        <div>
          <h3 id="fingerprint-schedule-title" class="font-semibold">模型指纹检测</h3>
          <p class="mt-1 text-sm text-muted-foreground">
            按模型列表排名顺序检测所选协议的前 N
            个模型；同一渠道的检测依次运行。采样会向上游发送真实请求，可能产生费用。
          </p>
        </div>
        <SettingRow
          v-model="form.fingerprint.enabled"
          title="定时检测"
          description="关闭后保留已有结果，不再启动新检测。"
          switch-label="启用模型指纹定时检测"
        />
        <div class="grid gap-4 sm:grid-cols-2">
          <UiInput
            v-model.number="form.fingerprint.intervalMinutes"
            type="number"
            min="5"
            max="10080"
            label="检测间隔（分钟）"
          />
          <UiInput v-model.number="form.fingerprint.topN" type="number" min="1" max="20" label="每个协议检测前 N 名" />
        </div>
        <UiSelect
          v-model="form.fingerprint.protocols"
          :items="protocolOptions"
          :return-object="false"
          label="检测协议"
          multiple
          inline-chips
          closable-chips
        />
        <div class="rounded-control bg-muted/40 p-3 text-sm" role="status" aria-live="polite">
          <p>
            {{ editor.status.value?.running ? '指纹检测运行中' : '指纹检测空闲' }} · 上次检查
            {{ formatTime(editor.status.value?.lastRunAt ?? 0) }} · 下次检查
            {{ formatTime(editor.status.value?.nextRunAt ?? 0) }}
          </p>
          <p v-if="editor.status.value?.checked" class="mt-1 text-muted-foreground">
            上次启动 {{ editor.status.value.checked }} 个模型检测任务
          </p>
          <p v-if="editor.status.value?.lastError" class="mt-1 text-destructive">{{ editor.status.value.lastError }}</p>
        </div>
      </section>

      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="insights-schedule-title">
        <div>
          <h3 id="insights-schedule-title" class="font-semibold">复盘与群聊</h3>
          <p class="mt-1 text-sm text-muted-foreground">群聊可能发起真实模型调用；只有启用相关功能后才会执行。</p>
        </div>
        <SettingRow
          v-model="form.chatEnabled"
          title="群聊功能"
          description="开启成员同步、摘要整理与群聊发言相关任务。"
          switch-label="启用群聊功能"
        />
        <p v-if="!form.chatEnabled" class="text-sm text-muted-foreground">群聊已关闭，发言频率将在重新启用后生效。</p>
        <SettingRow
          v-model="form.chatTimedSpeech"
          title="定时群聊发言"
          description="按基础间隔调度；新成员加入后进入短时活跃期。"
          switch-label="启用定时群聊发言"
        />
        <div class="grid gap-4 sm:grid-cols-2">
          <UiInput
            v-model.number="form.chatIntervalMinutes"
            type="number"
            min="5"
            max="1440"
            label="群聊基础间隔（分钟）"
          />
          <UiInput
            v-model.number="form.chatActiveMinutes"
            type="number"
            min="1"
            max="1440"
            label="活跃期发言间隔（分钟）"
          />
          <UiInput
            v-model.number="form.chatJitterPercent"
            type="number"
            min="0"
            max="90"
            label="发言随机浮动（百分比）"
          />
          <UiInput
            v-model.number="form.chatActiveWindowMinutes"
            type="number"
            min="1"
            max="1440"
            label="成员加入后的活跃期（分钟）"
          />
          <UiInput v-model.number="form.chatActiveRounds" type="number" min="1" max="100" label="活跃期最多发言轮数" />
          <UiInput
            v-model.number="form.insightsPollSeconds"
            type="number"
            min="5"
            max="3600"
            label="复盘与群聊任务检查间隔（秒）"
          />
        </div>
        <SettingRow
          v-model="form.chatAwaySpeech"
          title="无新素材时继续发言"
          description="允许定时群聊在没有新对话素材时仍生成话题。"
          switch-label="无新素材时允许群聊发言"
        />
        <SettingRow
          v-model="form.reviewAutoEnabled"
          title="自动复盘"
          description="按等待时间整理已结束会话。"
          switch-label="启用自动复盘"
        />
        <UiInput
          v-model.number="form.reviewIdleMinutes"
          type="number"
          min="1"
          max="10080"
          label="会话结束后自动复盘等待时间（分钟）"
        />
      </section>

      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="maintenance-schedule-title">
        <div>
          <h3 id="maintenance-schedule-title" class="font-semibold">素材与客户端维护</h3>
          <p class="mt-1 text-sm text-muted-foreground">这些任务按其功能开关或数据来源运行。</p>
        </div>
        <SettingRow
          v-model="form.disguiseAutoUpdate"
          title="伪装版本自动同步"
          description="启用后定时查询上游注册表版本。"
          switch-label="自动同步伪装版本"
        />
        <div class="grid gap-4 sm:grid-cols-2">
          <UiInput
            v-model.number="form.extractionMinutes"
            type="number"
            min="1"
            max="1440"
            label="对话素材抽取间隔（分钟）"
          />
          <UiInput
            v-model.number="form.disguiseSyncMinutes"
            type="number"
            min="5"
            max="10080"
            label="伪装版本同步间隔（分钟）"
          />
          <UiInput
            v-model.number="form.skillsRepairMinutes"
            type="number"
            min="1"
            max="1440"
            label="Skills 副本补齐间隔（分钟）"
          />
          <UiInput
            v-model.number="form.skillsCollectMinutes"
            type="number"
            min="1"
            max="10080"
            label="本机 Skills 收集间隔（分钟）"
          />
        </div>
      </section>

      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="keepalive-schedule-title">
        <div>
          <h3 id="keepalive-schedule-title" class="font-semibold">缓存保活</h3>
          <p class="mt-1 text-sm text-muted-foreground">
            这里只列出正在运行或已暂停的保活任务；提示词、缓存命中要求和输出上限仍在渠道设置中维护。
          </p>
        </div>
        <p v-if="!keepaliveRows.length" class="text-sm text-muted-foreground">
          暂无正在运行或已暂停的缓存保活任务。可在渠道设置的“调度与容量”中开启。
        </p>
        <div
          v-for="item in keepaliveRows"
          :key="`${item.protocol}:${item.channelId}`"
          class="grid gap-4 border-t border-border pt-4 md:grid-cols-2"
        >
          <div class="min-w-0">
            <p class="font-medium">{{ protocolLabel(item.protocol) }} · {{ item.channelName || item.channelId }}</p>
            <p class="mt-1 text-sm text-muted-foreground">{{ item.paused ? '当前已暂停' : '当前运行中' }}</p>
            <UiButton
              class="mt-3"
              color="error"
              variant="tonal"
              prepend-icon="mdi-delete"
              :disabled="saving"
              @click="removeKeepalive(item)"
              >删除</UiButton
            >
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <UiInput v-model.number="item.intervalSeconds" type="number" min="180" max="3540" label="心跳间隔（秒）" />
            <UiInput
              v-model.number="item.maxAttempts"
              type="number"
              min="0"
              max="10000"
              label="最大心跳次数（0 表示不限制）"
            />
            <UiInput
              v-model.number="item.maxIdleMinutes"
              type="number"
              min="0"
              max="1440"
              label="最长保活时间（分钟，0 表示不限制）"
            />
            <SettingRow
              v-model="item.paused"
              title="暂停保活"
              description="暂停期间停止采集与心跳，保留渠道保活配置。"
              switch-label="暂停缓存保活"
            />
          </div>
        </div>
      </section>

      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="lifecycle-schedule-title">
        <div>
          <h3 id="lifecycle-schedule-title" class="font-semibold">渠道生命周期维护</h3>
          <p class="mt-1 text-sm text-muted-foreground">定期处理临时渠道到期、促销到期和废弃渠道清理。</p>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <UiInput
            v-model.number="form.channelLifecycleMinutes"
            type="number"
            min="1"
            max="1440"
            label="生命周期检查间隔（分钟）"
          />
          <UiInput
            v-model.number="form.deprecatedCleanupHours"
            type="number"
            min="1"
            max="168"
            label="废弃渠道清理检查间隔（小时）"
          />
        </div>
      </section>

      <section class="space-y-4 border-b border-border pb-5" aria-labelledby="data-cleanup-schedule-title">
        <div>
          <h3 id="data-cleanup-schedule-title" class="font-semibold">数据清理与状态更新</h3>
          <p class="mt-1 text-sm text-muted-foreground">
            调整过期数据回收周期；不会改变日志、会话或安全数据的保留期限。
          </p>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <UiInput
            v-model.number="form.conversationCleanupMinutes"
            type="number"
            min="1"
            max="1440"
            label="对话观测清理间隔（分钟）"
          />
          <UiInput
            v-model.number="form.sessionCleanupMinutes"
            type="number"
            min="1"
            max="1440"
            label="Responses 历史清理间隔（分钟）"
          />
          <UiInput
            v-model.number="form.safetyHistoryCleanupMinutes"
            type="number"
            min="1"
            max="1440"
            label="安全审计清理间隔（分钟）"
          />
          <UiInput
            v-model.number="form.sensitiveMappingCleanupHours"
            type="number"
            min="1"
            max="168"
            label="脱敏映射清理间隔（小时）"
          />
          <UiInput
            v-model.number="form.metricsCleanupHours"
            type="number"
            min="1"
            max="168"
            label="指标数据清理间隔（小时）"
          />
          <UiInput
            v-model.number="form.logCleanupMinutes"
            type="number"
            min="1"
            max="1440"
            label="过期日志清理间隔（分钟）"
          />
          <UiInput
            v-model.number="form.fingerprintCleanupHours"
            type="number"
            min="1"
            max="168"
            label="指纹任务记录清理间隔（小时）"
          />
          <UiInput
            v-model.number="form.performanceScoreSeconds"
            type="number"
            min="5"
            max="600"
            label="渠道性能评分更新间隔（秒）"
          />
          <UiInput
            v-model.number="form.forestSyncSeconds"
            type="number"
            min="1"
            max="60"
            label="森林成长结算间隔（秒）"
          />
        </div>
      </section>
      <SettingsSaveAction :loading="saving" :disabled="!editor.dirty.value || saving" @click="editor.save"
        >保存定时配置</SettingsSaveAction
      >
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted } from 'vue'
import { API_TAB_LABELS } from '@/features/channels'
import type { useScheduleSettings } from '@/features/settings/composables/useScheduleSettings'
import type { CacheKeepaliveSchedule } from '@/types/settings'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { formatDateTimeOr } from '@/shared/utils/datetime'

const props = defineProps<{ editor: ReturnType<typeof useScheduleSettings>; saving: boolean }>()
const editor = props.editor
const form = computed(() => editor.value.value)
const keepaliveRows = computed(
  () => form.value?.cacheKeepalives.filter(item => !item.deleted && (item.enabled || item.paused)) ?? []
)
const protocolOptions = (['messages', 'responses', 'gemini', 'chat'] as const).map(value => ({
  value,
  title: API_TAB_LABELS[value]
}))
const protocolLabel = (value: keyof typeof API_TAB_LABELS) => API_TAB_LABELS[value]
const formatTime = (value: number) => formatDateTimeOr(value, '尚未运行')
/** 标记删除后随保存一起提交，服务端会清空该渠道的保活配置。 */
function removeKeepalive(item: CacheKeepaliveSchedule): void {
  item.deleted = true
  item.enabled = false
}
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  if (!editor.loaded.value) void editor.load()
  timer = setInterval(() => {
    void editor.refreshStatus().catch(cause => {
      editor.error.value = cause instanceof Error ? cause.message : '刷新检测状态失败'
    })
  }, 30_000)
})
onUnmounted(() => {
  if (timer) clearInterval(timer)
})
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
