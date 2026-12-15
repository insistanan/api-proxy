<template>
  <UiButton v-if="!hideTrigger" variant="outlined" size="small" :disabled="disabled" @click="show">{{
    scope ? '导入导出' : '拓展备份与恢复'
  }}</UiButton>
  <AppDialog
    v-model="open"
    :busy="busy"
    :title="scope === 'skills' ? 'Skills 导入导出' : scope === 'mcp' ? 'MCP 导入导出' : '拓展导入导出'"
    size="lg"
  >
    <div class="space-y-4">
      <p v-if="busy" role="status" class="text-sm text-muted-foreground">正在处理{{ mode }}…</p>
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <div class="flex gap-2">
        <UiButton
          v-for="tab in tabs"
          :key="tab"
          size="small"
          :disabled="busy"
          :variant="mode === tab ? 'tonal' : 'text'"
          @click="mode = tab"
          >{{ tab }}</UiButton
        >
      </div>
      <template v-if="mode === '导出'">
        <fieldset v-for="kind in kinds" :key="kind" :disabled="busy">
          <legend class="mb-2 font-semibold">
            {{ kind === 'skills' ? 'Skills' : 'MCP' }} · {{ selected[kind].length }}/{{ inventory[kind].length }}
          </legend>
          <button
            type="button"
            class="text-sm text-primary"
            @click="selected[kind] = selected[kind].length === inventory[kind].length ? [] : [...inventory[kind]]"
          >
            {{ selected[kind].length === inventory[kind].length ? '清空' : '全选' }}
          </button>
          <div class="grid max-h-48 gap-2 overflow-auto py-2 sm:grid-cols-2">
            <label v-for="name in inventory[kind]" :key="name" class="flex items-center gap-2 break-all">
              <input v-model="selected[kind]" type="checkbox" :value="name" />{{ name }}
            </label>
            <span v-if="!busy && !inventory[kind].length" class="text-sm text-muted-foreground">暂无可导出的条目</span>
          </div>
        </fieldset>
        <UiAlert v-if="selected.mcp.length" type="warning">导出的 MCP 文件包含已保存的真实密钥，请妥善保管。</UiAlert>
        <UiButton
          color="primary"
          :loading="busy"
          :disabled="!selected.skills.length && !selected.mcp.length"
          @click="download"
          >下载所选 {{ selected.skills.length + selected.mcp.length }} 项</UiButton
        >
      </template>
      <template v-else>
        <p v-if="plan" role="status" class="text-sm">
          {{ plan.entries.some(item => item.status) ? '导入结果' : '导入预览' }} · {{ plan.entries.length }} 项
        </p>
        <input type="file" accept=".json,.zip" :disabled="busy" aria-label="选择拓展备份" @change="choose" />
        <template v-if="plan">
          <p class="text-sm text-muted-foreground">勾选同名项目将替换本地内容。导入后请到对应页面确认分发。</p>
          <div class="max-h-80 space-y-2 overflow-auto">
            <label v-for="entry in plan.entries" :key="entry.id" class="flex flex-wrap items-center gap-2 break-all">
              <input v-model="apply" type="checkbox" :value="entry.id" :disabled="busy || !!entry.status" />
              {{ entry.id }} {{ entry.targets?.join('、') }}
              <span v-if="entry.status" class="text-sm">{{ entry.status }}</span>
              <span v-else-if="entry.conflict" class="text-sm text-warning">已存在</span>
            </label>
          </div>
          <UiButton
            v-if="!plan.entries.some(e => e.status)"
            color="primary"
            :loading="busy"
            :disabled="!apply.length"
            @click="restore"
            >导入所选 {{ apply.length }} 项</UiButton
          >
        </template>
      </template>
    </div>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { apiRequest, apiDownload, apiErrorText } from '@/shared/services/http'

type Selection = { skills: string[]; mcp: string[] }
type Plan = { revision: string; entries: { id: string; conflict: boolean; status?: string; targets?: string[] }[] }
const props = defineProps<{ scope?: keyof Selection; disabled?: boolean; hideTrigger?: boolean }>()
const emit = defineEmits<{ restored: [] }>()
const kinds = computed<(keyof Selection)[]>(() => (props.scope ? [props.scope] : ['skills', 'mcp']))
const tabs = ['导出', '导入']
const mode = ref('导出')
const open = ref(false)
const busy = ref(false)
const error = ref('')
const inventory = ref<Selection>({ skills: [], mcp: [] })
const selected = ref<Selection>({ skills: [], mcp: [] })
const plan = ref<Plan>()
const apply = ref<string[]>([])
let file: File | undefined
async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
  } catch (e) {
    error.value = apiErrorText(e)
  } finally {
    busy.value = false
  }
}
function show() {
  open.value = true
  file = undefined
  apply.value = []
  mode.value = '导出'
  plan.value = undefined
  selected.value = { skills: [], mcp: [] }
  inventory.value = { skills: [], mcp: [] }
  void run(async () => {
    inventory.value = await apiRequest<Selection>('/extensions/inventory')
  })
}
function download() {
  void run(async () => {
    const blob = await apiDownload('/extensions/export', selected.value)
    const link = document.createElement('a')
    link.href = URL.createObjectURL(blob)
    link.download = selected.value.skills.length ? 'api-proxy-extensions.zip' : 'mcp.json'
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  })
}
function choose(event: Event) {
  file = (event.target as HTMLInputElement).files?.[0]
  plan.value = undefined
  if (!file) return
  void run(async () => {
    const next = await apiRequest<Plan>('/extensions/import', {
      method: 'POST',
      body: file,
      headers: { 'Content-Type': 'application/octet-stream' }
    })
    apply.value = next.entries.filter(entry => !entry.conflict).map(entry => entry.id)
    plan.value = next
  })
}
function restore() {
  if (!file || !plan.value) return
  const params = new URLSearchParams({ revision: plan.value.revision })
  apply.value.forEach(id => params.append('apply', id))
  void run(async () => {
    plan.value = await apiRequest<Plan>('/extensions/import?' + params, {
      method: 'POST',
      body: file,
      headers: { 'Content-Type': 'application/octet-stream' }
    })
    emit('restored')
  })
}
defineExpose({ show })
</script>
