<template>
  <AppDialog
    v-model="open"
    title="检查 Skill 更新"
    description="检查已关联的上游来源，选中的 Skill 才会更新。"
    size="lg"
    :busy="applying"
  >
    <UiAlert v-if="error" type="error" class="mb-3">{{ error }}</UiAlert>
    <p v-if="checking" role="status" class="text-sm">正在检查上游版本…</p>
    <p v-else-if="!rows.length && !error" class="text-sm text-muted-foreground">当前没有已关联上游的项目 Skill。</p>
    <p v-if="unlinked" class="my-2 text-sm text-muted-foreground">
      {{ unlinked }} 项未关联上游。旧 Skill、从 Git 恢复的 Skill 和本地导入项不会按名称自动匹配。
    </p>
    <p v-if="applying" role="status" class="mb-2 text-sm">正在更新 {{ activeName }} · 剩余 {{ selected.length }} 项</p>
    <div v-if="rows.length" class="max-h-[55vh] space-y-2 overflow-auto pr-2">
      <div v-for="row in rows" :key="row.name" class="rounded-md border border-border p-3">
        <div class="flex flex-wrap items-center gap-2">
          <label class="flex items-center gap-2 font-medium">
            <input
              v-if="row.status === 'available' && !outcomes.has(row.name)"
              v-model="selected"
              type="checkbox"
              class="accent-primary"
              :value="row.name"
              :disabled="applying || checking"
            />
            {{ row.name }}
          </label>
          <UiBadge
            size="small"
            :color="row.status === 'available' ? 'info' : row.localModified || row.error ? 'warning' : undefined"
          >
            {{ statusLabels[row.status] }}
          </UiBadge>
          <a
            v-if="row.upstreamUrl"
            :href="row.upstreamUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="text-sm text-primary underline"
          >
            {{ row.repository }}
          </a>
          <span v-else class="text-sm text-muted-foreground">{{ row.repository }}</span>
        </div>
        <div class="mt-1 text-xs text-muted-foreground">
          安装版本 {{ row.installed.slice(0, 8) }}
          <template v-if="row.latest && row.changes?.length"> → 上游版本 {{ row.latest.slice(0, 8) }}</template>
          <template v-if="agentsFor(row.name)"> · {{ agentsFor(row.name) }}</template>
        </div>
        <p v-if="row.localModified" class="mt-2 text-sm">
          项目副本与安装时不同，已保留。可对照上游目录和本地 Skill 后再处理。
        </p>
        <p v-if="row.error" class="mt-2 break-all text-sm">{{ row.error }}</p>
        <details v-if="row.localChanges?.length" class="mt-2 text-sm">
          <summary>本地文件变更（{{ row.localChanges.length }}）</summary>
          <ul class="my-1 ml-5 list-disc break-all">
            <li v-for="file in row.localChanges" :key="file.path">{{ changeLabels[file.kind] }} · {{ file.path }}</li>
          </ul>
        </details>
        <details v-if="row.changes?.length" class="mt-2 text-sm">
          <summary>上游文件变更（{{ row.changes.length }}）</summary>
          <ul class="my-1 ml-5 list-disc break-all">
            <li v-for="file in row.changes" :key="file.path">{{ changeLabels[file.kind] }} · {{ file.path }}</li>
          </ul>
        </details>
        <p v-if="outcomes.has(row.name)" class="mt-2 whitespace-pre-line break-words text-sm" role="status">
          {{ outcomes.get(row.name) }}
        </p>
      </div>
    </div>
    <template #actions>
      <UiButton variant="text" :loading="checking" :disabled="applying" @click="check">重新检查</UiButton>
      <UiButton color="primary" :loading="applying" :disabled="checking || !selected.length" @click="applySelected">
        更新所选（{{ selected.length }}）
      </UiButton>
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { skillsApi } from '@/api/skills'
import type { SkillUpdate } from '@/types'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{ updated: [] }>()
const { catalog } = useSkillsPage()
const auth = useAuthStore()
const unlinked = computed(
  () => catalog.skills.value.filter(skill => skill.locationKey === 'project' && !skill.repository).length
)
const rows = ref<SkillUpdate[]>([])
const selected = ref<string[]>([])
const outcomes = ref(new Map<string, string>())
const error = ref('')
const checking = ref(false)
const applying = ref(false)
const activeName = ref('')
const reads = useLatestLoad(checking)
let active: AbortController | undefined

const statusLabels: Record<SkillUpdate['status'], string> = {
  available: '有更新',
  current: '已是最新',
  'local-modified': '本地有修改',
  error: '检查失败'
}
const changeLabels = { added: '新增', modified: '修改', deleted: '删除' }
const agentsFor = (name: string) =>
  catalog.managedAgentItems.value
    .filter(agent => catalog.isAgentEnabled(name, agent.key))
    .map(agent => agent.label)
    .join('、')

async function check() {
  if (checking.value || applying.value) return
  rows.value = []
  selected.value = []
  outcomes.value.clear()
  error.value = ''
  await reads.run(
    signal => skillsApi.checkSkillUpdates(signal),
    response => {
      rows.value = response.updates.sort(
        (left, right) => Number(left.status === 'current') - Number(right.status === 'current')
      )
    },
    err => {
      error.value = apiErrorText(err)
    }
  )
}

async function applySelected() {
  if (checking.value || applying.value) return
  const request = new AbortController()
  active = request
  applying.value = true
  let changed = false
  try {
    for (const row of rows.value) {
      if (request.signal.aborted) break
      if (!selected.value.includes(row.name) || outcomes.value.has(row.name)) continue
      if (!row.latest || !row.revision) {
        outcomes.value.set(row.name, '已跳过，缺少版本信息，请重新检查')
        selected.value = selected.value.filter(name => name !== row.name)
        continue
      }
      activeName.value = row.name
      try {
        const { report } = await skillsApi.applySkillUpdate(row.name, row.latest, row.revision, request.signal)
        changed = true
        row.installed = row.latest
        row.status = 'current'
        row.changes = undefined
        outcomes.value.set(
          row.name,
          [`项目 Skill 已更新；Agent 更新 ${report.synced}，跳过 ${report.skipped}`, ...(report.errors ?? [])].join(
            '\n'
          )
        )
      } catch (err) {
        if (request.signal.aborted || (err instanceof DOMException && err.name === 'AbortError')) break
        if (err instanceof ApiError && err.committed) changed = true
        outcomes.value.set(
          row.name,
          `${err instanceof ApiError && err.committed ? '已写入，请核对' : '更新失败'} · ${apiErrorText(err)}`
        )
      }
      selected.value = selected.value.filter(name => name !== row.name)
    }
  } finally {
    if (active === request) {
      active = undefined
      applying.value = false
      if (changed) emit('updated')
    }
  }
}

watch(open, value => {
  if (value) void check()
  else if (checking.value) reads.invalidate()
})
watch(
  () => auth.generation,
  () => {
    reads.invalidate()
    active?.abort()
    active = undefined
    applying.value = false
    rows.value = []
    selected.value = []
    outcomes.value.clear()
    error.value = ''
    open.value = false
  }
)
onUnmounted(() => active?.abort())
</script>
