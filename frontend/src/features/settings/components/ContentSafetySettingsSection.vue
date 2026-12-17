<template>
  <section aria-labelledby="content-safety-settings-title">
    <div class="section-heading">
      <div class="flex flex-wrap items-center gap-2">
        <h2 id="content-safety-settings-title" class="text-lg font-bold">内容安全</h2>
        <UiBadge color="warning" variant="tonal">实验性功能</UiBadge>
      </div>
      <UiButton variant="outlined" size="small" prepend-icon="mdi-format-list-bulleted" to="/blocked-logs"
        >拦截记录</UiButton
      >
    </div>

    <form @submit.prevent="submit">
      <div class="safety-group">
        <SettingRow
          v-model="contentSafety.enabled"
          class="safety-master-row"
          title="启用内容安全"
          description="关闭后不执行内容检测、脱敏还原和命令审批，保留下方规则配置。保存后对新请求生效。"
          description-class="mt-1"
          switch-label="启用内容安全"
        />
      </div>

      <div v-if="contentSafety.enabled">
        <div class="safety-group">
          <SettingRow class="safety-master-row" title="敏感数据处置">
            <template #description>
              <p v-if="contentSafety.sensitiveData.mode === 'mask'" class="mt-1 text-xs text-muted-foreground">
                模型接收占位符，客户端正文与工具参数按已授权映射还原。跨轮恢复需要稳定会话标识；签名内容、敏感数字或无法还原的工具参数可能被阻断。
              </p>
              <p v-else-if="contentSafety.sensitiveData.mode === 'block'" class="mt-1 text-xs text-muted-foreground">
                检测到受保护的敏感数据时阻断请求，不向上游发送。
              </p>
              <p v-else role="alert" class="mt-1 text-xs text-destructive">无法识别原处置模式，请重新选择。</p>
            </template>
            <UiToggleGroup v-model="contentSafety.sensitiveData.mode" aria-label="敏感数据处置" class="mode-toggle">
              <UiButton value="block" prepend-icon="mdi-shield-lock" selected-class="disposal-toggle__block">
                阻断
              </UiButton>
              <UiButton value="mask" prepend-icon="mdi-eye-off" selected-class="disposal-toggle__mask">
                可逆脱敏
              </UiButton>
            </UiToggleGroup>
          </SettingRow>
        </div>

        <UiAlert v-if="legacyWordFilterEnabled" type="info" class="mb-4">
          当前配置保留了旧敏感词检测。启用内容安全并保存本页时将关闭该检测，保留个人信息、凭据和危险命令保护。
        </UiAlert>

        <h3 class="mt-6 text-base font-semibold">检测规则与审批</h3>
        <div v-for="group in ruleGroups" :key="group.key" class="safety-group">
          <SettingRow
            v-model="contentSafety[group.key].enabled"
            class="safety-master-row"
            :title="group.title"
            :description="group.hint"
            description-class="mt-1"
            :switch-label="'启用' + group.title"
          />
          <div v-if="contentSafety[group.key].enabled" class="option-grid">
            <UiCheckbox
              v-for="item in group.rules"
              :key="item.value"
              v-model="contentSafety[group.key].enabledRules"
              :value="item.value"
              :label="item.label"
              :disabled="!contentSafety[group.key].enabled"
              density="compact"
              :color="group.color"
              hide-details
            />
          </div>
          <Transition v-if="group.key === 'sensitiveInfo'" name="ui-expand">
            <div
              v-if="
                invalidIPScope ||
                (contentSafety.sensitiveInfo.enabled && contentSafety.sensitiveInfo.enabledRules.includes('ip_address'))
              "
              class="mode-setting-row ip-scope-row"
            >
              <div class="text-sm">
                IP 掩码范围
                <p v-if="invalidIPScope" role="alert" class="mt-1 text-xs text-destructive">
                  无法识别原 IP 掩码范围，请重新选择。
                </p>
              </div>
              <UiToggleGroup
                v-model="contentSafety.sensitiveInfo.ipMaskScope"
                aria-label="IP 掩码范围"
                class="mode-toggle"
              >
                <UiButton value="public" selected-class="scope-toggle__selected">仅公网地址</UiButton>
                <UiButton value="all" selected-class="scope-toggle__selected">全部地址</UiButton>
              </UiToggleGroup>
            </div>
          </Transition>
          <Transition v-if="group.key === 'dangerousCmd'" name="ui-expand">
            <div v-if="contentSafety.dangerousCmd.enabled" class="ai-gate-panel">
              <SettingRow
                v-model="contentSafety.dangerousCmd.aiGate.enabled"
                class="ai-gate-head-row"
                description="关闭时，规则命中直接拦截。开启后增加一次模型审批：AI 判安全立即交付，事后否决不能撤回执行；判危险才等待人工确认，超时或审批失败则拦截。"
                description-class="mt-1"
                switch-label="启用危险命令 AI 闸门"
              >
                <template #title> <UiIcon size="18" class="mr-1" color="warning">mdi-brain</UiIcon> AI 闸门 </template>
              </SettingRow>
              <div v-if="contentSafety.dangerousCmd.aiGate.enabled" class="ai-gate-options">
                <UiAlert type="warning" class="w-full"
                  >人工审批仅适用于当前待处理的命令。模型已放行的操作无法撤回。</UiAlert
                >
                <UiSelect
                  v-model="contentSafety.dangerousCmd.aiGate.protocol"
                  :items="gateProtocolItems"
                  label="审批协议"
                  class="ai-gate-select"
                  @update:model-value="resetGateTarget"
                />
                <ChannelPicker
                  v-model="contentSafety.dangerousCmd.aiGate.channelId"
                  v-model:selected-model="contentSafety.dangerousCmd.aiGate.model"
                  :options="eligibleGateChannels"
                  :loading="gateChannelsLoading"
                  :error="gateChannelsError"
                  show-model
                  allow-auto
                  label="判断渠道"
                  model-label="审批模型"
                  class="ai-gate-channel-picker"
                  @valid="gateSelectionValid = $event"
                />
                <p v-if="!isDecisionGate" class="text-xs text-muted-foreground">
                  渠道和模型均留空时，优先使用已启用的全局 AI 配置。
                </p>
                <UiInput
                  v-model.number="contentSafety.dangerousCmd.aiGate.waitSeconds"
                  type="number"
                  min="3"
                  max="120"
                  label="人工确认窗口（秒）"
                  density="compact"
                  class="ai-gate-wait"
                />
              </div>
              <div v-if="contentSafety.dangerousCmd.aiGate.enabled" class="text-sm text-muted-foreground mt-2">
                {{ gateProtocolHint }}
              </div>
            </div>
          </Transition>
        </div>

        <details class="safety-group" :open="advancedSafetyActive">
          <summary class="cursor-pointer text-base font-medium">
            高级规则与放行例外{{ advancedSafetyActive ? '（已有启用项）' : '' }}
          </summary>
          <p class="mt-2 text-sm text-muted-foreground">
            用于处理误报和自定义敏感数据。工具白名单跳过该工具输入、输出的上行检测；放行值会绕过对应上行检测，请仅添加确认可公开的内容。
          </p>
          <div class="safety-group">
            <SettingRow
              v-model="contentSafety.whitelist.enabled"
              class="safety-master-row"
              title="白名单"
              switch-label="启用白名单放行"
            />
            <UiSelect
              v-model="contentSafety.whitelist.toolNames"
              searchable
              creatable
              :disabled="!contentSafety.whitelist.enabled"
              label="放行工具名"
              placeholder="例如 tavily-search、tavily_search"
              multiple
              closable-chips
              class="mt-3"
            />
          </div>

          <div class="safety-group">
            <SettingRow v-model="contentSafety.allowlist.enabled" class="safety-master-row" switch-label="启用放行列表">
              <template #title>
                <UiIcon size="18" class="mr-1" color="success">mdi-check-underline-circle</UiIcon> 放行列表
              </template>
            </SettingRow>
            <UiSelect
              v-model="contentSafety.allowlist.entries"
              searchable
              creatable
              :disabled="!contentSafety.allowlist.enabled"
              label="精确放行值"
              placeholder="整段文本完全相等时放行，例如 10.0.0.5、localhost"
              multiple
              closable-chips
              class="mt-3"
            />
            <p class="mt-2 text-xs text-muted-foreground">
              仅当整段文本与该值完全相同才跳过检测；即使条目包含 <code>*</code> 也按普通字符精确匹配。
            </p>
            <UiSelect
              v-model="contentSafety.allowlist.patterns"
              searchable
              creatable
              :disabled="!contentSafety.allowlist.enabled"
              label="通配放行模式"
              placeholder="例如 sk-demo-*、*@example.com"
              multiple
              closable-chips
              class="mt-3"
            />
            <p class="mt-2 text-xs text-muted-foreground">
              通配模式只过滤命中的区间（不使用整段放行），不能单独填 <code>*</code>。工具白名单优先于上述两种放行。
            </p>
          </div>

          <div class="safety-group">
            <SettingRow
              v-model="contentSafety.customRules.enabled"
              class="safety-master-row"
              switch-label="启用自定义检测规则"
            >
              <template #title>
                <UiIcon size="18" class="mr-1" color="warning">mdi-regex</UiIcon> 自定义检测规则
              </template>
            </SettingRow>
            <div v-if="contentSafety.customRules.enabled" class="custom-rules-editor">
              <div v-for="(rule, index) in contentSafety.customRules.rules" :key="index" class="custom-rule-row">
                <UiInput v-model="rule.name" label="规则名" density="compact" hide-details class="custom-rule-name" />
                <UiInput v-model="rule.type" label="类型前缀" density="compact" hide-details class="custom-rule-type" />
                <UiInput
                  v-model="rule.pattern"
                  label="正则表达式"
                  density="compact"
                  hide-details
                  class="custom-rule-pattern"
                />
                <UiButton
                  icon
                  size="small"
                  variant="text"
                  color="error"
                  aria-label="删除规则"
                  @click="contentSafety.customRules.rules.splice(index, 1)"
                >
                  <UiIcon size="18">mdi-delete</UiIcon>
                </UiButton>
              </div>
              <UiButton
                variant="tonal"
                size="small"
                color="primary"
                prepend-icon="mdi-plus"
                :disabled="contentSafety.customRules.rules.length >= 50"
                @click="addCustomRule"
              >
                添加规则
              </UiButton>
            </div>
          </div>
        </details>
        <p class="mt-3 text-sm text-muted-foreground">
          桌面提醒在右上角消息中心启用和测试。浏览器通知需要保持管理台打开。
        </p>
      </div>

      <UiAlert v-if="notice" :type="notice.type" class="mt-5">
        {{ notice.message }}
      </UiAlert>

      <UiAlert v-if="conflict" type="warning" class="mt-4">
        <div class="space-y-2">
          <p class="font-medium">服务端内容安全设置已变化，当前未保存修改已保留。</p>
          <p v-if="conflict.refreshing" class="text-xs">正在读取服务端最新变化…</p>
          <p v-else-if="conflict.refreshError" class="text-xs text-destructive">
            读取服务端最新配置失败：{{ conflict.refreshError }}
          </p>
          <ul v-else-if="conflict.changes.length" class="list-disc pl-5 text-xs space-y-1">
            <li v-for="(item, index) in conflict.changes" :key="index">{{ item }}</li>
          </ul>
          <div class="flex flex-wrap gap-2 pt-1">
            <UiButton
              size="small"
              variant="outlined"
              :disabled="saving || conflict.refreshing"
              @click="emit('adopt-server')"
            >
              采用服务端最新配置
            </UiButton>
            <UiButton
              v-if="conflict.refreshError"
              size="small"
              variant="text"
              :disabled="saving || conflict.refreshing"
              @click="emit('refresh-conflict')"
            >
              重新读取变化
            </UiButton>
          </div>
        </div>
      </UiAlert>

      <SettingsSaveAction type="submit" :loading="saving" :disabled="!dirty || gateSubmitBlocked"
        >保存内容安全设置</SettingsSaveAction
      >
    </form>
  </section>
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import ChannelPicker from '@/shared/components/domain/ChannelPicker.vue'
import { computed, onMounted, ref, watch } from 'vue'
import type { ContentSafetySettings, CredentialRule, DangerousCommandRule, SensitiveInfoRule } from '@/types'
import { securityGateApi } from '@/api/security'
import type { SettingsNotice as Notice } from '@/features/settings/composables/types'
import type { ContentSafetyConflictState } from '@/features/settings/composables/useContentSafetySettings'

import { hasValidIPMaskScope } from '@/features/settings/utils/contentSafetyForm'

const contentSafety = defineModel<ContentSafetySettings>({ required: true })
const invalidIPScope = computed(() => !hasValidIPMaskScope(contentSafety.value.sensitiveInfo.ipMaskScope))
const props = defineProps<{
  saving: boolean
  dirty: boolean
  notice: Notice
  conflict?: ContentSafetyConflictState | null
}>()
const emit = defineEmits<{ save: []; 'adopt-server': []; 'refresh-conflict': [] }>()

const sensitiveInfoRules: Array<{ value: SensitiveInfoRule; label: string }> = [
  { value: 'phone', label: '手机号' },
  { value: 'id_card', label: '身份证号' },
  { value: 'email', label: '邮箱' },
  { value: 'ip_address', label: 'IP 地址' },
  { value: 'bank_card', label: '银行卡号' }
]

const credentialRules: Array<{ value: CredentialRule; label: string }> = [
  { value: 'api_key', label: '已知 API Key / Token' },
  { value: 'named_secret', label: '密码与命名密钥' },
  { value: 'private_key', label: 'PEM 私钥' },
  { value: 'connection_string', label: '数据库连接串' },
  { value: 'high_entropy', label: '高熵环境变量值' }
]

const dangerousCommandRules: Array<{ value: DangerousCommandRule; label: string }> = [
  { value: 'destructive', label: '破坏性命令' },
  { value: 'download_execute', label: '远程下载执行' },
  { value: 'reverse_shell', label: '反弹 Shell' },
  { value: 'privilege_escalation', label: '权限提升' },
  { value: 'environment_tampering', label: '环境变量篡改' }
]

const ruleGroups = [
  { key: 'sensitiveInfo', title: '个人信息保护', color: 'primary', rules: sensitiveInfoRules, hint: '' },
  { key: 'credential', title: '凭据保护', color: 'error', rules: credentialRules, hint: '' },
  {
    key: 'dangerousCmd',
    title: '危险命令检测',
    color: 'warning',
    rules: dangerousCommandRules,
    hint: '在交付 Bash、exec_command 等已知执行工具前检查。拦截会结束当前响应，Agent 可能报错或重试；本地权限和沙箱仍由 Agent 管理。'
  }
] as const

// 审批候选按命令审核使用的协议筛选。
const gateProtocolItems = [
  { title: '大模型对话 API', value: 'chat' },
  { title: 'Decisions API（原生决策格式）', value: 'decisions' }
]
const gateChannels = ref<Awaited<ReturnType<typeof securityGateApi.getGateChannels>>['channels']>([])
const gateChannelsLoading = ref(false)
const gateChannelsError = ref('')
const loadGateChannels = async () => {
  if (gateChannelsLoading.value) return
  gateChannelsLoading.value = true
  gateChannelsError.value = ''
  try {
    gateChannels.value = (await securityGateApi.getGateChannels()).channels
  } catch (error) {
    gateChannelsError.value = error instanceof Error ? error.message : '读取审批渠道失败'
  } finally {
    gateChannelsLoading.value = false
  }
}
const isDecisionGate = computed(() =>
  ['decisions', 'systemone'].includes(contentSafety.value.dangerousCmd.aiGate.protocol ?? 'chat')
)
const eligibleGateChannels = computed(() =>
  gateChannels.value.filter(channel =>
    isDecisionGate.value ? channel.kind === 'decisions' : channel.kind !== 'decisions'
  )
)
const gateSelectionValid = ref(true)
const gateProtocolHint = computed(() => {
  switch (contentSafety.value.dangerousCmd.aiGate.protocol) {
    case 'systemone':
    case 'decisions':
      return '使用 Decisions 渠道调用 /v1/decisions，复用 state 和具名 questions 的原生决策格式；渠道启用完整 URL 时按配置地址发送。'
    default:
      return '使用 Messages、Responses、Chat 或 Gemini 渠道；只将命中本地规则的执行工具命令送审。'
  }
})

const legacyWordFilterEnabled = computed(() => contentSafety.value.sensitiveWord.enabled)
const advancedSafetyActive = computed(
  () =>
    contentSafety.value.whitelist.enabled ||
    contentSafety.value.customRules.enabled ||
    (contentSafety.value.allowlist.enabled &&
      (contentSafety.value.allowlist.entries.some(
        entry => !['127.0.0.1', 'localhost', '0.0.0.0', '::1'].includes(entry)
      ) ||
        contentSafety.value.allowlist.patterns.length > 0))
)

const resetGateTarget = () => {
  contentSafety.value.dangerousCmd.aiGate.channelId = ''
  contentSafety.value.dangerousCmd.aiGate.model = ''
}

// 危险命令检测总开关关闭时联动关闭 AI 闸门：闸门依赖检测，检测关闭后
// 闸门面板隐藏但开关状态会残留为开启，导致保存被依赖校验拦下且无处可关。
watch(
  () => contentSafety.value.dangerousCmd.enabled,
  enabled => {
    if (!enabled) {
      contentSafety.value.dangerousCmd.aiGate.enabled = false
    }
  }
)

const addCustomRule = () => {
  contentSafety.value.customRules.rules.push({ name: '', type: '', pattern: '' })
}

const gateSubmitBlocked = computed(
  () =>
    contentSafety.value.enabled &&
    contentSafety.value.dangerousCmd.enabled &&
    contentSafety.value.dangerousCmd.aiGate.enabled &&
    !gateSelectionValid.value
)

const submit = () => {
  if (props.saving || !props.dirty || gateSubmitBlocked.value) return
  emit('save')
}

onMounted(() => {
  void loadGateChannels()
})
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
