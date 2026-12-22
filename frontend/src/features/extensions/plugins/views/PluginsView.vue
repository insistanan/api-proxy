<template>
  <div class="space-y-4">
    <PageHeader :compact="embedded" title="插件" description="查看已安装插件、浏览推荐及管理市场源。">
      <UiButton
        variant="outlined"
        size="small"
        prepend-icon="mdi-refresh"
        :loading="loading"
        :disabled="starting"
        @click="refresh"
        >刷新</UiButton
      >
    </PageHeader>
    <div class="flex flex-wrap items-end gap-3 border-b border-border pb-3">
      <UiSelect v-model="agent" :items="agentOptions" label="客户端" class="min-w-44" :disabled="busy" />
      <UiToggleGroup v-if="agent === 'dsh'" v-model="dshMode" :disabled="busy"
        ><UiButton value="profile" :disabled="busy">本地配置方案</UiButton
        ><UiButton value="runtime" :disabled="busy">运行实例</UiButton></UiToggleGroup
      >
      <UiSelect
        v-if="agent === 'dsh' && !runtimeMode"
        :model-value="profile"
        :items="profileOptions"
        label="DSH 配置方案"
        class="min-w-44"
        :disabled="busy"
        @update:model-value="selectProfile"
      />
    </div>
    <div class="flex flex-wrap items-center gap-3">
      <UiToggleGroup v-model="tab" class="max-w-full flex-wrap" aria-label="插件目录">
        <UiButton value="installed"
          >{{ agent === 'opencode' ? '已配置' : '已安装'
          }}{{ listing ? ' · ' + listing.installed.length : '' }}</UiButton
        >
        <UiButton value="discover">{{ discoveredCount === null ? '发现' : `发现 · ${discoveredCount}` }}</UiButton>
        <UiButton v-if="hasMarketTab" value="markets">市场源</UiButton>
      </UiToggleGroup>
      <UiInput
        v-if="tab !== 'markets'"
        :model-value="query"
        clearable
        label="筛选当前插件"
        density="compact"
        class="min-w-44 flex-1"
        @update:model-value="query = $event ?? ''"
      />
      <UiButton
        v-if="tab === 'installed' && (bundledCount || bundledOnly)"
        size="small"
        :variant="bundledOnly ? 'tonal' : 'text'"
        :aria-pressed="bundledOnly"
        @click="bundledOnly = !bundledOnly"
        >捆绑插件 · {{ bundledCount }}</UiButton
      >
      <UiButton
        v-if="agent === 'dsh' && !runtimeMode && profile && profile !== 'desktop'"
        variant="text"
        :disabled="busy || !listing"
        @click="repairProfile"
        >修复方案依赖</UiButton
      >
    </div>
    <PluginRuntimeConnection
      v-if="runtimeMode"
      v-model:address="runtimeAddress"
      v-model:token="runtimeToken"
      :runtime="listing?.runtime"
      :busy="busy"
      :connecting="connecting"
      @connect="connectRuntime"
      @disconnect="disconnectRuntime"
    />
    <p class="text-sm font-medium [overflow-wrap:anywhere]" role="status">当前目标 · {{ targetLabel }}</p>
    <section v-if="agent === 'opencode'" class="space-y-3 rounded-card border border-border p-4">
      <form class="flex flex-wrap items-center gap-3" @submit.prevent="addOpenCode">
        <UiInput
          v-model.trim="packageSpec"
          label="npm 包名或指定版本"
          placeholder="oh-my-openagent@latest"
          density="compact"
          class="min-w-60 flex-1"
          :disabled="busy"
        />
        <UiButton type="submit" variant="tonal" :disabled="changesBlocked || !listing || !packageSpec"
          >添加插件</UiButton
        >
      </form>
      <p class="text-xs text-muted-foreground">
        将写入当前机器的 OpenCode 全局配置，重启 OpenCode 后生效。请仅添加可信来源。
      </p>
    </section>
    <p v-else class="text-xs text-muted-foreground">
      {{
        agent === 'dsh'
          ? runtimeMode
            ? '运行实例的真实状态来自原生 Loader；已选中与加载成功分别展示。'
            : '当前磁盘 profile 的依赖与加载选择；运行状态未知。'
          : '默认管理后端运行账户的用户级插件；其他范围只读展示。'
      }}
    </p>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <UiAlert v-for="(notice, index) in listing?.notices" :key="index" type="info">{{ notice }}</UiAlert>
    <form v-if="npmAgent && tab === 'discover'" class="flex flex-wrap items-center gap-3" @submit.prevent="searchNpm">
      <UiInput
        v-model.trim="npmQuery"
        :label="agent === 'pi' ? '搜索 npm 全目录中的 pi-package' : '在 npm 中搜索 OpenCode 插件'"
        density="compact"
        class="min-w-60 flex-1"
        :disabled="busy"
      />
      <UiButton type="submit" variant="tonal" :disabled="busy" :loading="loading">搜索 npm</UiButton>
      <span v-if="discoverReady && listing?.discovery" class="text-xs text-muted-foreground"
        >npm 约 {{ listing.discovery.total }} 项 · 当前批次 {{ listing.available.length }} 项</span
      >
      <UiButton
        v-if="discoverReady && listing?.discovery"
        size="small"
        variant="text"
        :disabled="busy || loading || listing.discovery.offset <= 0"
        @click="npmBatch(-250)"
        >前一批</UiButton
      >
      <UiButton
        v-if="discoverReady && listing?.discovery"
        size="small"
        variant="text"
        :disabled="
          busy ||
          loading ||
          !listing.available.length ||
          listing.discovery.offset + listing.available.length >= listing.discovery.total ||
          listing.discovery.offset >= 100000
        "
        @click="npmBatch(250)"
        >后一批</UiButton
      >
    </form>
    <PluginTaskStatus v-if="task" :task="task" @cancel="cancelTask" />
    <PluginVersionsPanel
      v-if="versionTarget"
      :version-target="versionTarget"
      :versions="versions"
      :version-loading="versionLoading"
      :changes-blocked="changesBlocked"
      @close="closeVersions"
      @update="updateVersion"
    />
    <PluginMarkets
      v-if="tab === 'markets' && hasMarketTab"
      v-model="marketSource"
      :markets="listing?.markets"
      :agent="agent"
      :profile="profile"
      :loading="loading"
      :error="error"
      :changes-blocked="changesBlocked"
      @change="changeMarket"
    />
    <PluginRecommendations
      v-if="tab === 'discover' && recommendations.length"
      :recommendations="recommendations"
      :agent="agent"
      :changes-blocked="changesBlocked"
      :discover-ready="discoverReady"
      @install="operate('install', $event)"
      @search="searchPickedPackage"
    />
    <div v-if="tab !== 'markets'" class="overflow-hidden rounded-card border border-border">
      <div v-if="!entries.length" class="space-y-2 p-8 text-center text-sm text-muted-foreground">
        <p>{{ emptyMessage }}</p>
        <UiButton
          v-if="!loading && !error && tab === 'installed' && !query && !bundledOnly"
          size="small"
          variant="tonal"
          @click="tab = 'discover'"
          >浏览推荐与发现</UiButton
        >
        <UiButton
          v-if="!loading && !error && tab === 'discover' && hasMarketTab && !query"
          size="small"
          variant="text"
          @click="tab = 'markets'"
          >查看市场源</UiButton
        >
        <UiButton
          v-if="!loading && !error && tab === 'discover' && agent === 'pi' && !query"
          size="small"
          variant="text"
          href="https://www.npmjs.com/search?q=keywords%3Api-package"
          target="_blank"
          rel="noreferrer"
          >浏览 npm 上的 pi 插件</UiButton
        >
      </div>
      <PluginCatalogEntry
        v-for="entry in pageEntries"
        :key="`${entry.id}:${entry.scope}:${entry.marketplace}`"
        :entry="entry"
        :agent="agent"
        :listing="listing"
        :runtime-mode="runtimeMode"
        :installed-tab="tab === 'installed'"
        :installed="tab !== 'installed' && userInstalled(entry)"
        :changes-blocked="changesBlocked"
        :discover-ready="discoverReady"
        @check-versions="checkVersions"
        @operate="operate"
      />
    </div>
    <div v-if="pages > 1" class="flex items-center justify-end gap-3 text-sm">
      <span>共 {{ entries.length }} 项</span>
      <UiPagination v-model="page" :length="pages" aria-label="插件目录分页" />
    </div>
    <ConfirmDialog v-bind="confirmDialog" />
  </div>
</template>

<script setup lang="ts">
defineProps<{ embedded?: boolean }>()
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import type { PluginAgent, PluginEntry, PluginListing } from '@/types/agent-plugins'
import { pluginsApi } from '@/features/extensions/plugins/services/plugins'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import PluginTaskStatus from '@/features/extensions/plugins/components/PluginTaskStatus.vue'
import PluginVersionsPanel from '@/features/extensions/plugins/components/PluginVersionsPanel.vue'
import PluginCatalogEntry from '@/features/extensions/plugins/components/PluginCatalogEntry.vue'
import PluginRuntimeConnection from '@/features/extensions/plugins/components/PluginRuntimeConnection.vue'
import PluginMarkets from '@/features/extensions/plugins/components/PluginMarkets.vue'
import { usePluginTasks } from '@/features/extensions/plugins/composables/usePluginTasks'
import PluginRecommendations from '@/features/extensions/plugins/components/PluginRecommendations.vue'
import { usePluginCatalog } from '@/features/extensions/plugins/composables/usePluginCatalog'
import { usePluginVersions } from '@/features/extensions/plugins/composables/usePluginVersions'

const auth = useAuthStore(),
  { pending, askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const agent = ref<PluginAgent>('claude'),
  profile = ref(''),
  marketSource = ref(''),
  error = ref(''),
  loading = ref(false)
const discoverReady = ref(false),
  discoveredCount = ref<number | null>(null)
const listing = ref<PluginListing>()
const dshMode = ref('profile'),
  runtimeAddress = ref(''),
  runtimeToken = ref(''),
  connecting = ref(false)
const npmQuery = ref(''),
  npmSearch = ref(''),
  npmOffset = ref(0)
const runtimeMode = computed(() => agent.value === 'dsh' && dshMode.value === 'runtime')
const packageSpec = ref('')
const npmAgent = computed(() => agent.value === 'pi' || agent.value === 'opencode')
const hasMarketTab = computed(() => !npmAgent.value && !runtimeMode.value)
const catalogReads = useLatestLoad(loading)
const runtimeWrites = useLatestLoad(connecting)
const report = (cause: unknown) => {
  error.value = apiErrorText(cause)
}
const {
  tab,
  bundledOnly,
  query,
  page,
  entries,
  pageEntries,
  pages,
  bundledCount,
  emptyMessage,
  recommendations,
  userInstalled
} = usePluginCatalog({ agent, listing, loading, error, runtimeMode, discoverReady })
const { versionTarget, versions, versionLoading, closeVersions, checkVersions } = usePluginVersions(
  () => listing.value?.runtime?.id,
  report
)
const { task, starting, poll, startTask, cancelTask } = usePluginTasks({ agent, report, onPoll: refreshAfterPoll })
async function refreshAfterPoll(finished: boolean) {
  if (finished) {
    resetDiscovery()
    await load()
  } else if (
    runtimeMode.value &&
    listing.value?.runtime?.connected &&
    !loading.value &&
    !busy.value &&
    document.visibilityState === 'visible'
  )
    await load()
}

const agentOptions = [
  { title: 'Claude Code', value: 'claude' },
  { title: 'GPT / Codex', value: 'codex' },
  { title: 'OpenCode', value: 'opencode' },
  { title: 'pi', value: 'pi' },
  { title: 'DSH', value: 'dsh' }
]
const targetLabel = computed(() => {
  if (agent.value !== 'dsh') return agentOptions.find(option => option.value === agent.value)?.title
  if (runtimeMode.value) return 'DSH 运行实例（profile 未核实）'
  return profile.value ? `DSH · profile ${profile.value}` : 'DSH · 未选择 profile'
})
const profileOptions = computed(() => (listing.value?.profiles ?? []).map(value => ({ title: value, value })))
const busy = computed(
  () => starting.value || connecting.value || Boolean(pending.value) || task.value?.state === 'running'
)
const changesBlocked = computed(
  () =>
    busy.value ||
    loading.value ||
    (runtimeMode.value && Boolean(listing.value?.runtime?.error || listing.value?.runtime?.unconfirmed))
)
function load() {
  if (!auth.isAuthenticated) return
  error.value = ''
  const discover = tab.value === 'discover'
  if (discover) resetDiscovery()
  return catalogReads.run(
    signal =>
      pluginsApi.list(
        agent.value,
        runtimeMode.value ? '' : profile.value,
        discover,
        signal,
        runtimeMode.value,
        npmSearch.value,
        npmOffset.value
      ),
    result => {
      listing.value = result
      if (discover) {
        discoverReady.value = true
        discoveredCount.value = result.available.length
      }
      if (agent.value === 'dsh' && !runtimeMode.value && profile.value !== result.profile)
        profile.value = result.profile
    },
    report
  )
}
function addOpenCode() {
  const id = packageSpec.value
  const revision = listing.value?.revision
  if (!id || !revision || changesBlocked.value || agent.value !== 'opencode') return
  askConfirm({
    title: '添加 OpenCode 插件',
    message: `将「${id}」加入用户级配置？OpenCode 加载插件时会执行第三方代码。`,
    confirmText: '添加',
    confirmColor: 'primary',
    action: () =>
      startTask(
        signal =>
          pluginsApi.action({ agent: 'opencode', profile: '', operation: 'add', id, revision, enabled: true }, signal),
        () => {
          packageSpec.value = ''
        }
      )
  })
}
function operate(operation: 'install' | 'update' | 'remove' | 'toggle', entry: PluginEntry, version = '') {
  if (
    changesBlocked.value ||
    (operation === 'remove' && (!entry.removable || entry.distribution === 'bundled')) ||
    (operation === 'update' && !entry.updateable)
  )
    return
  if (operation === 'install' && (!discoverReady.value || !entry.installable || userInstalled(entry))) return
  const targetAgent = agent.value,
    targetRuntime = runtimeMode.value,
    targetProfile = targetRuntime ? '' : profile.value,
    revision = entry.revision ?? listing.value?.revision ?? ''
  const verb = {
    install: targetAgent === 'opencode' ? '添加' : '安装',
    update: '更新',
    remove: '移除',
    toggle: entry.enabled ? '停用' : '启用'
  }[operation]
  const targetVersion = version || entry.version
  const target = targetRuntime
    ? `连接的 DSH 实例 ${listing.value?.runtime?.address ?? ''}（profile 未核实）`
    : targetAgent === 'dsh'
      ? `DSH profile「${targetProfile}」中的所有会话`
      : `${targetLabel.value} 后端运行账户的用户级配置`
  const messages = [
    `${verb}「${entry.name || entry.id}」${targetVersion ? ` ${targetVersion}` : ''}？作用范围：${target}。`
  ]
  if (entry.marketplace) messages.push(`来源：${entry.marketplace}`)
  if (targetAgent === 'opencode') {
    if (operation === 'update') messages.push('将版本改为 npm 的 latest 对应版本，覆盖当前版本选择。')
    if (operation === 'remove') messages.push('将移除该插件的配置和选项，保留本地缓存。')
    else if (operation === 'toggle' && entry.enabled)
      messages.push('插件选项将保存在全局配置旁的停用记录中，重新启用时恢复。')
    else messages.push('重启 OpenCode 后将加载第三方代码。请确认插件来源可信。')
  } else {
    if (operation === 'install' || operation === 'update')
      messages.push('原生包管理器可能下载依赖并运行包声明的安装步骤。')
    if (operation === 'remove')
      messages.push('确认后由客户端移除。依赖该插件的功能可能不可用，插件的本地私有数据不会一并清理。')
  }
  if (operation === 'remove' && entry.distribution === 'runtime')
    messages.push('这是 OpenAI 运行时插件，移除可能影响对应的文档、表格或其他能力。若只是暂时不用，可以先停用。')
  if (operation === 'toggle' && entry.enabled && entry.distribution === 'bundled')
    messages.push('这是客户端捆绑插件。停用后，新会话可能无法使用它提供的功能；可以随时在此重新启用。')
  askConfirm({
    title: `${verb}${entry.distribution === 'bundled' ? '捆绑插件' : '插件'}`,
    message: messages.join('\n\n'),
    confirmText: operation === 'remove' ? '确认移除' : verb,
    cancelText: operation === 'remove' ? '保留插件' : '取消',
    confirmColor: operation === 'remove' ? 'error' : 'primary',
    action: () => {
      error.value = ''
      return startTask(
        signal =>
          pluginsApi.action(
            {
              agent: targetAgent,
              profile: targetProfile,
              operation,
              id: entry.id,
              revision,
              enabled: !entry.enabled,
              runtime: targetRuntime,
              version
            },
            signal
          ),
        undefined,
        cause => {
          error.value = `${apiErrorText(cause)}；若请求已提交，请刷新任务状态核对。`
        }
      )
    }
  })
}
async function refresh() {
  resetDiscovery()
  await Promise.allSettled([load(), poll()])
}
function searchNpm() {
  npmSearch.value = npmQuery.value
  npmOffset.value = 0
  query.value = ''
  page.value = 1
  void load()
}
function searchPickedPackage(name: string) {
  npmQuery.value = name
  searchNpm()
}
function npmBatch(delta: number) {
  npmOffset.value = Math.max(0, Math.min(100000, (listing.value?.discovery?.offset ?? 0) + delta))
  page.value = 1
  void load()
}
function changeMarket(operation: 'add' | 'remove', source: string) {
  if (changesBlocked.value || !source || !hasMarketTab.value || (agent.value === 'dsh' && !profile.value)) return
  const targetAgent = agent.value,
    targetProfile = profile.value,
    revision = listing.value?.revision ?? ''
  const removing = operation === 'remove'
  askConfirm({
    title: removing ? '移除市场源' : '添加市场源',
    message: `${removing ? '移除' : '添加'}「${source}」${targetAgent === 'dsh' ? `，作用于 profile「${targetProfile}」` : ''}？${removing ? '移除后可能无法从此市场发现或更新插件。' : ''}`,
    confirmText: removing ? '确认移除' : '添加市场源',
    confirmColor: removing ? 'error' : 'primary',
    action: () =>
      startTask(
        signal =>
          pluginsApi.market({ agent: targetAgent, profile: targetProfile, operation, source, revision }, signal),
        () => {
          marketSource.value = ''
        }
      )
  })
}
function resetDiscovery() {
  discoverReady.value = false
  discoveredCount.value = null
}
function selectProfile(value?: string) {
  const next = value ?? ''
  if (next === profile.value) return
  profile.value = next
  resetDiscovery()
  page.value = 1
  void load()
}
watch(agent, () => {
  packageSpec.value = ''
  npmQuery.value = ''
  npmSearch.value = ''
  npmOffset.value = 0
  profile.value = ''
  listing.value = undefined
  bundledOnly.value = false
  query.value = ''
  marketSource.value = ''
  resetDiscovery()
  closeVersions()
})
watch(hasMarketTab, available => {
  if (!available && tab.value === 'markets') tab.value = 'installed'
})
watch(runtimeMode, () => {
  listing.value = undefined
  resetDiscovery()
  closeVersions()
})
watch([agent, tab, runtimeMode], () => {
  page.value = 1
  void load()
})
watch(
  () => auth.requestSignal,
  () => {
    packageSpec.value = ''
    npmQuery.value = ''
    npmSearch.value = ''
    npmOffset.value = 0
    catalogReads.invalidate()
    runtimeWrites.invalidate()
    listing.value = undefined
    runtimeToken.value = ''
    error.value = ''
    resetDiscovery()
    cancelConfirm()
    closeVersions()
  },
  { flush: 'sync' }
)
onMounted(() => {
  void load()
  void poll()
})
onUnmounted(() => {
  runtimeToken.value = ''
})

function updateVersion(version: string) {
  if (versionTarget.value) operate('update', versionTarget.value, version)
}
function repairProfile() {
  const targetProfile = profile.value,
    revision = listing.value?.revision ?? ''
  askConfirm({
    title: '修复 DSH profile 依赖',
    message: `请先停止 DSH profile「${targetProfile}」。继续将按当前 package.json 重装此 profile 的依赖，用于处理原生安装恢复失败；可能下载依赖和执行包声明的安装步骤，不会删除锁文件或运行记录。`,
    confirmText: '已停止，开始修复',
    confirmColor: 'primary',
    action: () =>
      startTask(signal =>
        pluginsApi.action(
          { agent: 'dsh', profile: targetProfile, operation: 'repair', id: '', revision, enabled: false },
          signal
        )
      )
  })
}
function changeRuntime(write: (signal: AbortSignal) => Promise<unknown>, afterWrite?: () => void) {
  if (connecting.value) return
  return runtimeWrites.run(
    write,
    async () => {
      afterWrite?.()
      await load()
    },
    report
  )
}
async function connectRuntime() {
  if (connecting.value) return
  error.value = ''
  const session = auth.requestSignal
  try {
    await changeRuntime(signal => pluginsApi.connect(runtimeAddress.value, runtimeToken.value, signal))
  } finally {
    if (!session.aborted) runtimeToken.value = ''
  }
}
function disconnectRuntime() {
  return changeRuntime(signal => pluginsApi.disconnect(listing.value?.runtime?.id ?? '', signal), closeVersions)
}
</script>
