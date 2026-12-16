<template>
  <AppDialog
    :model-value="dialogOpen"
    :title="editingIndex === null && !editingSource ? '新增 MCP' : '编辑 MCP'"
    description="支持粘贴启动命令自动识别，或分项填写连接信息。"
    size="lg"
    :confirm="{ text: '应用到列表' }"
    @update:model-value="closeEditor"
    @confirm="submitForm"
  >
    <UiAlert v-if="formError" type="error" class="mb-4">{{ formError }}</UiAlert>
    <UiAlert v-if="importHint" type="info" class="mb-4">{{ importHint }}</UiAlert>
    <UiToggleGroup :model-value="inputMode" class="mb-4" @update:model-value="setInputMode">
      <UiButton value="command">粘贴命令</UiButton>
      <UiButton value="fields">分项填写</UiButton>
    </UiToggleGroup>
    <div class="grid grid-cols-12 gap-4">
      <UiInput
        v-model="form.name"
        class="min-w-0 col-span-12 md:col-span-6"
        label="名称"
        hint="仅允许字母、数字、下划线和连字符，1–64 个字符"
        persistent-hint
      />
      <UiSelect
        class="min-w-0 col-span-12 md:col-span-6"
        :model-value="form.transport"
        :items="TRANSPORT_OPTIONS"
        label="传输方式"
        @update:model-value="onTransportChange"
      />
    </div>
    <template v-if="inputMode === 'command' && form.transport === 'stdio'">
      <UiTextarea
        :model-value="commandText"
        label="MCP 启动命令"
        placeholder="npx -y @playwright/mcp@latest --extension"
        hint="粘贴完整命令，自动识别命令、参数和名称；支持带引号的路径与参数。"
        rows="3"
        :error-messages="commandParseError"
        @update:model-value="applyCommandText"
      />
      <div v-if="form.command && !commandParseError" class="command-preview mt-3 mb-4 text-sm">
        <div>
          命令：<code>{{ form.command }}</code>
        </div>
        <JsonPreviewTrigger :data="form.argsText" title="MCP 参数"
          >参数：<code>{{ form.argsText }}</code></JsonPreviewTrigger
        >
        <JsonPreviewTrigger v-if="form.envText !== '{}'" :data="form.envText" title="MCP 环境变量"
          >环境变量：<code>{{ form.envText }}</code></JsonPreviewTrigger
        >
      </div>
    </template>
    <template v-else-if="form.transport === 'stdio'">
      <UiInput v-model="form.command" label="命令" placeholder="例如 npx" />
      <JsonPreviewTrigger :data="form.argsText" title="MCP 参数"
        ><UiTextarea
          v-model="form.argsText"
          label="参数"
          hint="支持 JSON 字符串数组，或每行一个参数（忽略空行）"
          rows="3"
          no-resize
      /></JsonPreviewTrigger>
      <JsonPreviewTrigger :data="form.envText" title="MCP 环境变量"
        ><UiTextarea
          v-model="form.envText"
          label="环境变量"
          hint="支持 JSON 对象，或每行一个 KEY=VALUE"
          rows="3"
          no-resize
      /></JsonPreviewTrigger>
    </template>
    <template v-else>
      <UiInput v-model="form.url" label="URL" placeholder="https://example.com/mcp" />
      <JsonPreviewTrigger :data="form.headersText" title="MCP 请求头"
        ><UiTextarea
          v-model="form.headersText"
          label="请求头"
          hint="支持 JSON 对象，或每行一个 KEY=VALUE"
          rows="3"
          no-resize
      /></JsonPreviewTrigger>
    </template>
    <div class="text-sm font-medium mt-2 mb-1">分发到</div>
    <div class="flex flex-wrap gap-4">
      <UiCheckbox
        v-for="agent in AGENT_OPTIONS"
        :key="agent.key"
        v-model="form.agents"
        :value="agent.key"
        :label="agent.label"
        density="compact"
        hide-details
      />
    </div>
  </AppDialog>
  <ConfirmDialog v-bind="confirmDialog" />
</template>

<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import {
  AGENT_OPTIONS,
  emptyForm,
  parseKeyValueLines,
  parseArgs,
  buildMcpServer,
  toPayload,
  configKey,
  sourceLabels,
  formFromServer,
  type McpFormState
} from '@/features/extensions/mcp/utils/mcpForm'
import type { DiscoveredRow } from '@/features/extensions/mcp/utils/mcpDiscovery'
import type { McpTableRow } from '@/features/extensions/mcp/utils/mcpTable'
import { formatMcpCommand, parseMcpCommand } from '@/features/extensions/mcp/utils/mcpCommand'
import type { McpTransport, McpServer, McpAgentKey } from '@/types'

const props = defineProps<{
  servers: McpServer[]
  applyDraft: (server: McpServer, index: number | null, previous?: McpServer, sources?: McpAgentKey[]) => void
}>()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const TRANSPORT_OPTIONS: { title: string; value: McpTransport }[] = [
  { title: 'stdio（本地命令）', value: 'stdio' },
  { title: 'http（远程地址）', value: 'http' }
]

const dialogOpen = ref(false)
const editingIndex = ref<number | null>(null)
const formError = ref('')
const form = reactive<McpFormState>(emptyForm())
const inputMode = ref<'command' | 'fields'>('command')
const commandText = ref('')
const { dirty: formDirty, markSaved: markFormLoaded } = useDraftSnapshot(() => [form, commandText.value])
watch(
  dialogOpen,
  open => {
    if (open) markFormLoaded()
  },
  { flush: 'sync' }
)
const commandParseError = ref('')
const suggestedCommandName = ref('')
const editingSource = ref<DiscoveredRow | null>(null)
const importHint = ref('')

const applyCommandText = (text: string) => {
  commandText.value = text
  commandParseError.value = ''
  try {
    const parsed = parseMcpCommand(text)
    form.transport = 'stdio'
    form.command = parsed.command ?? ''
    form.argsText = JSON.stringify(parsed.args ?? [])
    form.envText = JSON.stringify(parsed.env ?? {})
    if (!form.name || form.name === suggestedCommandName.value) form.name = parsed.suggestedName
    suggestedCommandName.value = parsed.suggestedName
  } catch (error) {
    commandParseError.value = error instanceof Error ? error.message : '命令识别失败'
  }
}

const setInputMode = (mode: 'command' | 'fields') => {
  if (mode === inputMode.value) return
  if (mode === 'command') {
    // 用 JSON 引号回填，保证从分项模式切回来时不丢失空参数和路径。
    try {
      const text = formatMcpCommand(form.command, parseArgs(form.argsText))
      const env = parseKeyValueLines(form.envText, '环境变量')
      commandText.value = Object.entries(env)
        .map(([key, value]) => `${key}=${formatMcpCommand(value)}`)
        .concat(text)
        .join(' ')
      form.transport = 'stdio'
      form.url = ''
      form.headersText = ''
      commandParseError.value = ''
    } catch (error) {
      formError.value = error instanceof Error ? error.message : '请先修正分项配置'
      return
    }
  }
  inputMode.value = mode
}

const openCreate = () => {
  importHint.value = ''
  editingSource.value = null
  editingIndex.value = null
  Object.assign(form, emptyForm())
  inputMode.value = 'command'
  commandText.value = ''
  commandParseError.value = ''
  suggestedCommandName.value = ''
  formError.value = ''
  dialogOpen.value = true
}

const openEdit = (row: McpTableRow) => {
  const { server, discovery } = row
  if (!server) return
  editingSource.value = discovery ?? null
  editingIndex.value = discovery ? null : row.index
  Object.assign(form, formFromServer(server))
  inputMode.value = 'fields'
  formError.value = ''
  if (discovery) {
    importHint.value = `来源：${sourceLabels(discovery.sources)}。修改后点击页面“保存”更新应用配置。`
    if (props.servers.some(server => server.name === row.name)) {
      form.name = `${row.name.slice(0, 42)}-${discovery.sources[0]}`
      importHint.value += '统一列表中已有不同的同名配置，已建议新名称。'
    }
  } else {
    importHint.value = server.agentConfigs
      ? '已保留各应用原有启动方式。修改命令、参数或连接信息后，将按新配置统一分发。'
      : ''
  }
  dialogOpen.value = true
}

// 切换传输方式时清空另一种传输的字段，避免残留的 command 或 url 被误提交。
const onTransportChange = (value: McpTransport) => {
  if (value === form.transport) return
  form.transport = value
  if (value === 'http') inputMode.value = 'fields'
  if (value === 'stdio') {
    form.url = ''
    form.headersText = ''
  } else {
    form.command = ''
    form.argsText = ''
    form.envText = ''
  }
}

function closeEditor(open: boolean) {
  if (open) return
  if (!formDirty.value) {
    dialogOpen.value = false
    return
  }
  askConfirm({
    message: '放弃当前 MCP 编辑内容？列表中的其他修改会保留。',
    confirmText: '放弃编辑',
    action: () => {
      dialogOpen.value = false
    }
  })
}

const submitForm = () => {
  try {
    if (inputMode.value === 'command') {
      applyCommandText(commandText.value)
      if (commandParseError.value) throw new Error(commandParseError.value)
    }
    const server = buildMcpServer(form, props.servers, editingIndex.value)
    const previous = editingIndex.value === null ? editingSource.value?.server : props.servers[editingIndex.value]
    if (previous && configKey({ ...server, name: previous.name }) === configKey(previous)) {
      server.agentConfigs = toPayload(previous).agentConfigs
    }
    // 已管理条目没有变化时不接管新来源，避免仅确认表单就产生待保存操作。
    if (
      editingIndex.value !== null &&
      previous &&
      JSON.stringify(toPayload(server)) === JSON.stringify(toPayload(previous))
    ) {
      dialogOpen.value = false
      return
    }
    props.applyDraft(server, editingIndex.value, previous, editingSource.value?.sources)
    dialogOpen.value = false
  } catch (error) {
    formError.value = error instanceof Error ? error.message : '表单校验失败'
  }
}

defineExpose({ openCreate, openEdit, dialogOpen, formDirty })
</script>

<style scoped>
@reference "@/styles/index.css";

.command-preview {
  @apply p-3 rounded-badge [background:color-mix(in_srgb,_var(--foreground)_4%,_transparent)] [overflow-wrap:anywhere];
}
</style>
