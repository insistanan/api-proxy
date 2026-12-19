<template>
  <UiButton variant="tonal" size="small" prepend-icon="mdi-puzzle-outline" :disabled="disabled" @click="show"
    >内置 Skill</UiButton
  >
  <AppDialog v-model="open" title="内置 Skill" size="md" :busy="busy">
    <UiAlert v-if="error" type="error" class="mb-3">{{ error }}</UiAlert>
    <UiSelect
      v-model="targets"
      :disabled="busy"
      :items="extraInstallLocations"
      item-title="agent"
      item-value="key"
      multiple
      label="同时安装到（可选）"
    />
    <section
      v-for="item in items"
      :key="item.id"
      class="flex flex-wrap items-start justify-between gap-3 border-t border-border py-4"
    >
      <div class="min-w-0 flex-1 space-y-1">
        <h3 class="font-semibold">{{ item.name }} · {{ item.version }}</h3>
        <p class="text-sm text-muted-foreground">{{ item.requirements }}</p>
        <p v-if="item.conflict" class="text-sm text-warning">
          {{ conflictSummary(item) }}
        </p>
        <p v-else-if="item.installed" class="text-sm text-muted-foreground">
          已安装 {{ item.installed }}
          <span v-if="item.update" class="ml-1 font-medium text-primary">· 可升级到 {{ item.version }}</span>
          <span v-else class="ml-1">· 已是最新</span>
        </p>
        <div v-if="item.projectPath" class="flex flex-wrap items-center gap-1.5 pt-0.5">
          <code class="max-w-full truncate rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">{{
            item.projectPath
          }}</code>
          <UiButton
            size="x-small"
            variant="text"
            prepend-icon="mdi-content-copy"
            :disabled="busy"
            @click="copyPath(item.projectPath)"
            >复制路径</UiButton
          >
        </div>
      </div>
      <div class="flex shrink-0 flex-wrap items-center gap-2">
        <UiButton size="small" variant="text" :disabled="busy" @click="showSettings(item.id)">
          {{ item.id === 'agent-orchestration' ? '打开编排' : '打开设置' }}
        </UiButton>
        <UiButton
          size="small"
          :color="actionColor(item)"
          :variant="actionVariant(item)"
          :disabled="busy"
          @click="handleAction(item)"
          >{{ actionLabel(item) }}</UiButton
        >
      </div>
    </section>
  </AppDialog>
  <!-- 两个弹窗传送到同一容器且层级相同，覆盖确认框需排在列表之后。 -->
  <ConfirmDialog v-bind="confirmDialog" />
</template>
<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { skillsApi } from '@/api/skills'
import type { BuiltinSkillItem } from '@/types'
import { apiErrorText } from '@/shared/services/http'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

defineProps<{ disabled: boolean }>()
const emit = defineEmits<{ installed: [] }>()

const { catalog, rememberList } = useSkillsPage()
const { extraInstallLocations } = catalog
const router = useRouter()
const { askConfirm, dialog: confirmDialog } = useConfirm()
const { copyText } = useClipboard()
const { showToast } = useToast()

const targets = ref<string[]>([])
const open = ref(false)
const busy = ref(false)
const items = ref<BuiltinSkillItem[]>([])
const error = ref('')

function conflictSummary(item: BuiltinSkillItem): string {
  if (item.conflictReason === 'modified') {
    return `已安装 ${item.installed || '旧版'}，但本地文件有改动，覆盖会丢失你的自定义修改`
  }
  return '本地已存在同名目录（非内置托管或缺少版本记录），覆盖会替换现有内容'
}

function selectedExistingTargets(item: BuiltinSkillItem): string[] {
  const existing = new Set(item.existingTargets ?? [])
  return targets.value.filter(target => existing.has(target))
}

function actionLabel(item: BuiltinSkillItem): string {
  if (item.conflict) return '覆盖安装'
  if (!item.installed) return '安装'
  if (item.update) return '升级'
  return '重新覆盖'
}

function actionColor(item: BuiltinSkillItem): string {
  return item.conflict ? 'warning' : 'primary'
}

function actionVariant(item: BuiltinSkillItem): 'flat' | 'tonal' | 'outlined' {
  if (!item.conflict && item.installed && !item.update) return 'outlined'
  return 'flat'
}

function needsOverwriteConfirm(item: BuiltinSkillItem): boolean {
  return item.conflict || (Boolean(item.installed) && !item.update) || selectedExistingTargets(item).length > 0
}

async function copyPath(path?: string) {
  if (!path) return
  await copyText(path, '已复制技能目录路径')
}

async function showSettings(id: string) {
  try {
    rememberList()
    const target =
      id === 'agent-orchestration'
        ? { path: '/agent-flow' }
        : {
            path: '/settings',
            query: { section: 'builtin-skills' },
            hash: `#builtin-${id}-heading`
          }
    const failure = await router.push(target)
    if (!failure) open.value = false
  } catch (cause) {
    error.value = apiErrorText(cause)
  }
}

async function loadItems() {
  items.value = await skillsApi.getBuiltinSkills()
}

async function show() {
  open.value = true
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    await loadItems()
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}

function handleAction(item: BuiltinSkillItem) {
  if (busy.value) return
  if (!needsOverwriteConfirm(item)) {
    void install(item, false)
    return
  }
  const affectedTargets = [...new Set([...(item.existingTargets ?? []), ...targets.value])]
  const lines = [`即将用内置「${item.name} ${item.version}」覆盖本地同名目录，现有自定义改动会被直接替换且不会保留。`]
  if (item.projectPath) {
    lines.push(`项目目录：${item.projectPath}`)
  }
  if (affectedTargets.length > 0) {
    lines.push(`同步涉及的客户端：${affectedTargets.join('、')}`)
  }
  lines.push('如需保留现有内容，请先复制路径备份后再继续。')
  askConfirm({
    title: `覆盖安装「${item.name}」？`,
    message: lines.join('\n'),
    confirmText: '确认覆盖',
    confirmColor: 'warning',
    action: () => install(item, true)
  })
}

async function install(item: BuiltinSkillItem, overwrite: boolean) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await skillsApi.installBuiltinSkill({
      id: item.id,
      revision: item.revision,
      targets: targets.value,
      overwrite
    })
    showToast(`「${item.name} ${item.version}」已${overwrite ? '覆盖安装' : item.update ? '升级' : '安装'}`, 'success')
    emit('installed')
    await loadItems()
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
</script>
