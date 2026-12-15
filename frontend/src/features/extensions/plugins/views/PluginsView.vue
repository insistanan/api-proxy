<template>
  <div class="space-y-4">
    <PageHeader v-if="!embedded" title="插件" description="查看已安装插件、浏览推荐及管理市场源。">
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
    <div v-else class="flex flex-wrap items-center justify-between gap-2">
      <p class="m-0 text-xs text-muted-foreground">查看已安装插件、浏览推荐及管理市场源。</p>
      <UiButton
        variant="outlined"
        size="small"
        prepend-icon="mdi-refresh"
        :loading="loading"
        :disabled="starting"
        @click="refresh"
        >刷新</UiButton
      >
    </div>
    <div class="flex flex-wrap items-end gap-3 border-b border-border pb-3">
      <UiSelect v-model="agent" :items="agentOptions" label="客户端" class="min-w-44" :disabled="busy" />
      <UiToggleGroup v-if="agent === 'dsh'" v-model="dshMode" :disabled="busy"
        ><UiButton value="profile" :disabled="busy">磁盘 profile</UiButton
        ><UiButton value="runtime" :disabled="busy">运行实例</UiButton></UiToggleGroup
      >
      <UiSelect
        v-if="agent === 'dsh' && !runtimeMode"
        v-model="profile"
        :items="profileOptions"
        label="DSH profile"
        class="min-w-44"
        :disabled="busy"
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
        >修复 profile 依赖</UiButton
      >
    </div>
    <section v-if="runtimeMode" class="space-y-3 rounded-card border border-border p-4">
      <div class="flex flex-wrap items-center gap-3">
        <strong class="flex-1">{{
          listing?.runtime?.connected ? `已连接 · ${listing.runtime.address}` : '连接运行中的 DSH'
        }}</strong
        ><UiButton
          v-if="listing?.runtime?.connected"
          size="small"
          variant="text"
          :disabled="busy"
          @click="disconnectRuntime"
          >断开连接</UiButton
        >
      </div>
      <p class="text-xs text-muted-foreground">
        连接后读取实时加载状态，并使用原生兼容性检查和更新恢复。实例未提供 profile 标识，此处与磁盘 profile 独立管理。
      </p>
      <form v-if="!listing?.runtime?.connected" class="flex flex-wrap items-end gap-3" @submit.prevent="connectRuntime">
        <UiInput
          v-model.trim="runtimeAddress"
          label="后端机器上的 DSH 地址"
          placeholder="http://127.0.0.1:端口"
          autocomplete="off"
          class="min-w-60 flex-1"
          :disabled="busy"
        />
        <UiInput
          v-model="runtimeToken"
          type="password"
          label="DSH 启动连接凭据（token）"
          autocomplete="off"
          class="min-w-60 flex-1"
          :disabled="busy"
        />
        <UiButton
          type="submit"
          variant="tonal"
          :loading="connecting"
          :disabled="busy || !runtimeAddress || !runtimeToken"
          >连接</UiButton
        >
      </form>
      <p class="text-xs text-muted-foreground">
        从 DSH 启动时的本机连接链接取得地址与 token。凭据仅用于当前后端内存连接，闲置 30 分钟失效；DSH 重启后重新连接。
      </p>
      <UiAlert v-if="listing?.runtime?.error" type="error"
        >{{ listing.runtime.error }}。请核对实例是否仍在运行；重启后断开并重新连接。</UiAlert
      >
      <UiAlert v-if="listing?.runtime?.unconfirmed" type="error"
        >原生请求 {{ listing.runtime.unconfirmed }} 的最终结果未确认，后续变更已暂停。请在原生端核对并停止、重新启动
        DSH，再断开并重新连接。</UiAlert
      >
    </section>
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
        管理后端账户的 OpenCode 全局配置。重启 OpenCode 后由客户端安装并加载插件。请仅添加可信来源。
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
    <section v-if="task" class="rounded-card border border-border p-4 text-sm" aria-live="polite">
      <div class="flex flex-wrap items-center gap-3">
        <strong
          >{{ operationLabel(task.operation) }} ·
          {{
            task.state === 'running'
              ? '进行中'
              : task.state === 'complete'
                ? '已完成'
                : task.state === 'cancelled'
                  ? '已取消'
                  : '失败'
          }}</strong
        ><span v-if="task.profile">profile: {{ task.profile }}</span
        ><span class="text-xs text-muted-foreground">{{ formatShortDateTime(task.started) }}</span
        ><UiButton v-if="task.state === 'running'" size="small" variant="text" @click="cancelTask">停止此任务</UiButton>
      </div>
      <p v-if="task.message" class="mt-2 whitespace-pre-wrap break-words">{{ task.message }}</p>
      <p v-if="task.runtime" class="mt-2 text-xs text-muted-foreground">操作目标：运行实例（profile 未核实）</p>
      <p v-if="task.nativeRequestId" class="mt-2 break-all text-xs text-muted-foreground">
        原生安装请求：{{ task.nativeRequestId }}
      </p>
      <p v-if="task.error" class="mt-2 whitespace-pre-wrap break-words text-destructive">{{ task.error }}</p>
      <p
        v-if="(task.state === 'failed' || task.state === 'cancelled') && task.committed"
        class="mt-2 text-muted-foreground"
      >
        操作可能已改变原生状态；请刷新核对，失败不会自动重试。
      </p>
    </section>
    <section v-if="versionTarget" class="space-y-3 rounded-card border border-border p-4" aria-live="polite">
      <div class="flex items-center gap-3">
        <strong class="flex-1">{{ versionTarget.name }} · 检查更新</strong
        ><UiButton size="small" variant="text" @click="closeVersions">关闭</UiButton>
      </div>
      <p v-if="versionLoading" class="text-sm text-muted-foreground">正在由原生管理器检查版本与兼容性…</p>
      <p v-if="versions?.status === 'refused'" class="text-sm text-destructive">{{ versions.reason }}</p>
      <p v-if="versions?.status === 'listed' && !versions.versions.length" class="text-sm text-muted-foreground">
        原生管理器没有列出更新版本。
      </p>
      <div
        v-for="version in versions?.versions"
        :key="version.version"
        class="flex flex-wrap items-center gap-3 border-t border-border pt-3 text-sm"
      >
        <div class="min-w-0 flex-1">
          <strong>{{ version.version }}</strong
          ><span v-if="version.prerelease" class="ml-2 text-xs text-warning">预发布</span
          ><span v-if="version.publishedAt" class="ml-2 text-xs text-muted-foreground">{{
            formatShortDateTime(version.publishedAt)
          }}</span>
          <p v-if="version.incompatible" class="mt-1 break-words text-destructive">
            与 DSH {{ version.incompatible.runtimeVersion }} 不兼容：{{
              requirementText(version.incompatible.requirements)
            }}
          </p>
          <p v-if="!version.bundle" class="mt-1 text-destructive">目标版本未声明 DSH 组合包</p>
          <p v-if="version.deprecated" class="mt-1 text-warning">已弃用：{{ version.deprecated }}</p>
        </div>
        <UiButton
          size="small"
          variant="tonal"
          :disabled="changesBlocked || !version.bundle || Boolean(version.incompatible)"
          @click="updateVersion(version.version)"
          >更新到此版本</UiButton
        >
      </div>
      <p v-if="versions?.omitted" class="text-xs text-muted-foreground">
        原生列表另省略 {{ versions.omitted }} 个版本。
      </p>
    </section>
    <section v-if="tab === 'markets' && hasMarketTab" class="space-y-4" aria-labelledby="plugin-markets-heading">
      <div class="border-b border-border pb-3">
        <h3 id="plugin-markets-heading" class="font-semibold">市场源</h3>
        <p class="mt-1 text-sm text-muted-foreground">市场源决定当前客户端能发现和安装哪些插件。</p>
      </div>
      <ul v-if="listing?.markets.length" class="divide-y divide-border">
        <li v-for="market in listing?.markets" :key="market.name" class="flex flex-wrap items-center gap-3 py-3">
          <div class="min-w-0 flex-1 break-all text-sm">
            <div class="flex flex-wrap items-center gap-2">
              <strong>{{ market.name }}</strong>
              <UiBadge v-if="market.bundled" size="x-small" color="info">客户端捆绑</UiBadge>
            </div>
            <p v-if="market.source !== market.name" class="mt-1 text-xs text-muted-foreground">{{ market.source }}</p>
          </div>
          <UiButton
            v-if="market.removable"
            size="small"
            variant="text"
            color="error"
            :disabled="changesBlocked"
            @click="changeMarket('remove', agent === 'dsh' ? market.source : market.name)"
            >移除</UiButton
          >
        </li>
      </ul>
      <p v-else-if="!loading && !error" class="text-sm text-muted-foreground">当前目录没有返回市场源。</p>
      <form class="flex flex-wrap items-end gap-3" @submit.prevent="changeMarket('add', marketSource)">
        <UiInput
          v-model.trim="marketSource"
          :label="agent === 'dsh' ? 'HTTPS 插件索引地址' : '市场仓库或地址'"
          class="min-w-0 flex-1"
          density="compact"
          hide-details
        />
        <UiButton
          type="submit"
          variant="tonal"
          :disabled="changesBlocked || !marketSource || (agent === 'dsh' && !profile)"
          >添加市场源</UiButton
        >
      </form>
    </section>
    <section
      v-if="tab === 'discover' && recommendations.length"
      class="space-y-3"
      aria-labelledby="plugin-recommendations-heading"
    >
      <div>
        <h3 id="plugin-recommendations-heading" class="font-semibold">推荐插件</h3>
        <p class="mt-1 text-sm text-muted-foreground">按用途挑选；能否安装以当前客户端目录为准。</p>
      </div>
      <ul class="grid border-y border-border md:grid-cols-3 md:divide-x md:divide-border">
        <li
          v-for="{ pick, installed, available } in recommendations"
          :key="pick.name"
          class="flex min-w-0 flex-col items-start gap-2 border-b border-border px-3 py-4 last:border-b-0 md:border-b-0"
        >
          <span class="text-xs text-muted-foreground">{{ pick.category }}</span>
          <strong class="break-all">{{ pick.name }}</strong>
          <p class="flex-1 text-sm text-muted-foreground">{{ pick.description }}</p>
          <UiBadge v-if="installed?.scope === 'user'" size="x-small" color="success">已安装</UiBadge>
          <UiButton
            v-else-if="available?.installable"
            size="small"
            variant="tonal"
            :disabled="changesBlocked || !discoverReady"
            @click="available && operate('install', available)"
            >安装</UiButton
          >
          <UiBadge v-else-if="installed" size="x-small">已在其他范围安装</UiBadge>
          <UiButton
            v-else-if="agent === 'pi' && discoverReady"
            size="small"
            variant="text"
            :disabled="changesBlocked"
            @click="searchPickedPackage(pick.name)"
            >在 npm 中查找</UiButton
          >
          <UiButton v-else size="small" variant="text" :href="pick.href" target="_blank" rel="noreferrer"
            >查看来源</UiButton
          >
        </li>
      </ul>
    </section>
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
      <article
        v-for="entry in pageEntries"
        :key="`${entry.id}:${entry.scope}:${entry.marketplace}`"
        class="flex flex-wrap items-center gap-4 border-b border-border px-4 py-4 last:border-0"
      >
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <strong class="break-all">{{ entry.name || entry.id }}</strong>
            <UiBadge v-if="entry.distribution === 'bundled'" size="x-small" color="info">客户端捆绑</UiBadge>
            <UiBadge v-else-if="entry.distribution === 'runtime'" size="x-small">OpenAI 运行时</UiBadge>
            <span v-if="entry.version" class="font-mono text-xs text-muted-foreground">{{ entry.version }}</span>
            <span v-if="entry.scope" class="text-xs text-muted-foreground">{{ scopeLabel(entry.scope) }}</span>
            <span
              v-if="entry.installed && (agent !== 'opencode' || entry.manageable)"
              class="text-xs"
              :class="entry.enabled ? 'text-success' : 'text-muted-foreground'"
              >{{ entry.enabled ? '已选中加载' : '未选中加载' }}</span
            >
          </div>
          <p v-if="entry.description" class="mt-1 line-clamp-2 text-sm text-muted-foreground">
            {{ entry.description }}
          </p>
          <p v-if="entry.marketplace" class="mt-1 truncate text-xs text-muted-foreground">{{ entry.marketplace }}</p>
          <p v-if="entry.reason" class="mt-1 text-xs text-muted-foreground">{{ entry.reason }}</p>
          <details v-if="runtimeMode && runtimeEntries(entry).length" class="mt-2 text-xs">
            <summary class="cursor-pointer">实际加载状态 · {{ runtimeEntries(entry).length }} 个组件</summary>
            <div v-for="component in runtimeEntries(entry)" :key="component.entryId" class="mt-2 break-all">
              <span
                :class="
                  component.fiberPhase === 'failed'
                    ? 'text-destructive'
                    : component.fiberPhase === 'active'
                      ? 'text-success'
                      : 'text-muted-foreground'
                "
                >{{ phaseName(component.fiberPhase) }}</span
              >
              · {{ component.moduleName }}
              <p v-if="component.diagnostic" class="mt-1 whitespace-pre-wrap text-destructive">
                {{ component.diagnostic }}
              </p>
            </div>
          </details>
          <p v-else-if="runtimeMode && entry.installed" class="mt-1 text-xs text-muted-foreground">
            原生 Loader 未提供此组合包的可关联运行条目
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <template v-if="tab === 'installed'">
            <UiButton
              v-if="entry.manageable"
              size="small"
              variant="tonal"
              :disabled="changesBlocked"
              @click="operate('toggle', entry)"
              >{{ entry.enabled ? '停用' : '启用' }}</UiButton
            >
            <UiButton
              v-if="entry.updateable"
              size="small"
              variant="text"
              :disabled="changesBlocked"
              @click="runtimeMode ? checkVersions(entry) : operate('update', entry)"
              >{{ runtimeMode ? '检查更新' : '更新' }}</UiButton
            >
            <UiButton
              v-if="entry.removable && entry.distribution !== 'bundled'"
              size="small"
              variant="text"
              color="error"
              :disabled="changesBlocked"
              @click="operate('remove', entry)"
              >移除</UiButton
            >
          </template>
          <UiButton
            v-else
            size="small"
            variant="tonal"
            :disabled="changesBlocked || !discoverReady || !entry.installable || userInstalled(entry)"
            @click="operate('install', entry)"
            >{{
              userInstalled(entry)
                ? agent === 'opencode'
                  ? '已配置'
                  : '已安装'
                : agent === 'opencode'
                  ? '添加'
                  : entry.distribution === 'bundled'
                    ? '客户端管理'
                    : !entry.installable
                      ? '不可安装'
                      : agent === 'dsh' && listing?.installed.some(item => item.name === entry.name)
                        ? '安装此版本'
                        : '安装'
            }}</UiButton
          >
        </div>
      </article>
    </div>
    <div v-if="pages > 1" class="flex items-center justify-end gap-3 text-sm">
      <span>共 {{ entries.length }} 项</span
      ><UiButton size="small" variant="text" :disabled="page <= 1" @click="page--">上一页</UiButton
      ><span>{{ page }} / {{ pages }}</span
      ><UiButton size="small" variant="text" :disabled="page >= pages" @click="page++">下一页</UiButton>
    </div>
    <ConfirmDialog v-bind="confirmDialog" />
  </div>
</template>

<script setup lang="ts">
defineProps<{ embedded?: boolean }>()
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import type { PluginAgent, PluginEntry, PluginListing, PluginTask, PluginVersions } from '@/types/agent-plugins'
import { pluginPicks } from '@/features/extensions/plugins/services/pluginPicks'
import { pluginsApi } from '@/features/extensions/plugins/services/plugins'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { formatShortDateTime } from '@/shared/utils/datetime'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'

const auth = useAuthStore(),
  { pending, askConfirm, dialog: confirmDialog, cancelConfirm } = useConfirm()
const agent = ref<PluginAgent>('claude'),
  profile = ref(''),
  tab = ref<'installed' | 'discover' | 'markets'>('installed'),
  query = ref(''),
  marketSource = ref(''),
  error = ref(''),
  loading = ref(false),
  starting = ref(false)
const bundledOnly = ref(false),
  discoverReady = ref(false),
  discoveredCount = ref<number | null>(null)
const listing = ref<PluginListing>(),
  task = ref<PluginTask>(),
  page = ref(1)
const dshMode = ref('profile'),
  runtimeAddress = ref(''),
  runtimeToken = ref(''),
  connecting = ref(false)
const versionTarget = ref<PluginEntry>(),
  versions = ref<PluginVersions>(),
  versionLoading = ref(false)
const npmQuery = ref(''),
  npmSearch = ref(''),
  npmOffset = ref(0)
const runtimeMode = computed(() => agent.value === 'dsh' && dshMode.value === 'runtime')
const packageSpec = ref('')
const npmAgent = computed(() => agent.value === 'pi' || agent.value === 'opencode')
const hasMarketTab = computed(() => !npmAgent.value && !runtimeMode.value)
const catalogReads = useLatestLoad(loading),
  versionReads = useLatestLoad(versionLoading)
const taskWrites = useLatestLoad(starting),
  runtimeWrites = useLatestLoad(connecting),
  cancelWrites = useLatestLoad()
const report = (cause: unknown) => {
  error.value = apiErrorText(cause)
}
let taskRequest: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined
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
const bundledCount = computed(
  () => listing.value?.installed.filter(entry => entry.distribution === 'bundled').length ?? 0
)
const searchFilter = computed(() => query.value.trim().toLocaleLowerCase())
const entries = computed(() => {
  const source =
    tab.value === 'installed' ? listing.value?.installed : discoverReady.value ? listing.value?.available : undefined
  return (
    source?.filter(
      entry =>
        (tab.value !== 'installed' || !bundledOnly.value || entry.distribution === 'bundled') &&
        [entry.id, entry.name, entry.description, entry.marketplace]
          .join(' ')
          .toLocaleLowerCase()
          .includes(searchFilter.value)
    ) ?? []
  )
})
const recommendations = computed(() =>
  (pluginPicks[agent.value] ?? [])
    .filter(pick =>
      [pick.name, pick.category, pick.description].join(' ').toLocaleLowerCase().includes(searchFilter.value)
    )
    .map(pick => {
      const matches = (entry: PluginEntry) => pick.ids.includes(packageIdentity(entry.id))
      const installed = listing.value?.installed.filter(matches) ?? []
      const available = discoverReady.value ? (listing.value?.available.filter(matches) ?? []) : []
      return {
        pick,
        installed: installed.find(entry => entry.scope === 'user') ?? installed[0],
        available: available.find(entry => entry.installable)
      }
    })
)
const emptyMessage = computed(() => {
  if (loading.value || (!listing.value && !error.value)) return '正在读取原生插件目录…'
  if (error.value && (!listing.value || (tab.value === 'discover' && !discoverReady.value)))
    return '未能读取插件目录，请刷新重试。'
  if (searchFilter.value) return '当前目录没有匹配的插件。'
  if (agent.value === 'opencode')
    return tab.value === 'installed'
      ? '还没有配置插件，可输入 npm 包名或从发现页添加。'
      : '没有匹配的 OpenCode 插件，也可以直接按包名添加。'
  if (tab.value === 'installed') return bundledOnly.value ? '没有捆绑插件。' : '当前范围还没有安装插件。'
  if (agent.value === 'pi') return 'npm 没有返回匹配的 pi 插件，可换一个关键词再搜。'
  if (runtimeMode.value) return '当前运行实例没有可发现的插件。'
  return '当前客户端没有返回可发现的插件。'
})
const pages = computed(() => Math.max(1, Math.ceil(entries.value.length / 50)))
const pageEntries = computed(() => entries.value.slice((page.value - 1) * 50, page.value * 50))
function packageIdentity(id: string) {
  if (agent.value !== 'pi' || !id.startsWith('npm:')) return id
  const versionSeparator = id.lastIndexOf('@')
  return versionSeparator > 'npm:'.length ? id.slice(0, versionSeparator) : id
}

function userInstalled(entry: PluginEntry) {
  if (agent.value === 'opencode') return listing.value?.installed.some(item => item.name === entry.name) ?? false
  return (
    listing.value?.installed.some(installed =>
      agent.value === 'dsh'
        ? installed.name === entry.name && installed.version === entry.version
        : installed.scope === 'user' && packageIdentity(installed.id) === packageIdentity(entry.id)
    ) ?? false
  )
}

function scopeLabel(scope: string) {
  const labels: Record<string, string> = { user: '用户级', project: '项目级', local: '本项目本机', managed: '组织管理' }
  return labels[scope] ?? scope
}

function operationLabel(operation: string) {
  const labels: Record<string, string> = {
    add: '添加插件',
    install: '安装插件',
    update: '更新插件',
    remove: '移除插件',
    toggle: '切换插件状态',
    repair: '修复依赖',
    'market-add': '添加市场源',
    'market-remove': '移除市场源',
    'market-refresh': '刷新市场源'
  }
  return labels[operation] ?? operation
}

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
function schedulePoll(delay: number) {
  clearTimeout(timer)
  timer = setTimeout(poll, delay)
}

async function poll() {
  if (!auth.isAuthenticated) return
  clearTimeout(timer)
  taskRequest?.abort()
  const request = new AbortController()
  taskRequest = request
  try {
    const result = await pluginsApi.tasks(agent.value, request.signal)
    if (request.signal.aborted) return
    const latest = result.tasks.sort((a, b) => b.started - a.started)[0]
    const wasRunning = task.value?.state === 'running'
    task.value = latest
    if (wasRunning && latest?.state !== 'running') {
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
  } catch (cause) {
    if (!request.signal.aborted) error.value = `查询插件任务失败：${apiErrorText(cause)}；将继续检查，也可手动刷新。`
  } finally {
    if (!request.signal.aborted) schedulePoll(task.value?.state === 'running' ? 1000 : 5000)
  }
}

function startTask(write: (signal: AbortSignal) => Promise<PluginTask>, afterStart?: () => void, onError = report) {
  if (starting.value) return
  return taskWrites.run(
    write,
    result => {
      taskRequest?.abort()
      task.value = result
      schedulePoll(500)
      afterStart?.()
    },
    onError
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
      messages.push('确认后由客户端移除。依赖该插件的功能可能不可用；本页面不会另外清理插件私有数据。')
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
function cancelTask() {
  const id = task.value?.id
  if (!id || cancelWrites.inFlight()) return
  return cancelWrites.run(
    signal => pluginsApi.cancel(id, signal),
    () => {},
    report
  )
}
function resetDiscovery() {
  discoverReady.value = false
  discoveredCount.value = null
}
watch(agent, () => {
  packageSpec.value = ''
  npmQuery.value = ''
  npmSearch.value = ''
  npmOffset.value = 0
  profile.value = ''
  listing.value = undefined
  task.value = undefined
  bundledOnly.value = false
  query.value = ''
  marketSource.value = ''
  resetDiscovery()
  closeVersions()
  clearTimeout(timer)
  void poll()
})
watch(profile, resetDiscovery)
watch(hasMarketTab, available => {
  if (!available && tab.value === 'markets') tab.value = 'installed'
})
watch(runtimeMode, () => {
  listing.value = undefined
  resetDiscovery()
  closeVersions()
})
watch([agent, profile, tab, runtimeMode], () => {
  page.value = 1
  void load()
})
watch(
  () => listing.value?.runtime?.id,
  (value, previous) => {
    if (value !== previous) closeVersions()
  }
)
watch([query, bundledOnly], () => {
  page.value = 1
})
watch(pages, value => {
  page.value = Math.min(page.value, value)
})
watch(
  () => auth.requestSignal,
  () => {
    packageSpec.value = ''
    npmQuery.value = ''
    npmSearch.value = ''
    npmOffset.value = 0
    catalogReads.invalidate()
    taskWrites.invalidate()
    runtimeWrites.invalidate()
    cancelWrites.invalidate()
    taskRequest?.abort()
    clearTimeout(timer)
    listing.value = undefined
    task.value = undefined
    runtimeToken.value = ''
    error.value = ''
    resetDiscovery()
    cancelConfirm()
    closeVersions()
  }
)
onMounted(() => {
  void load()
  void poll()
})
onUnmounted(() => {
  taskRequest?.abort()
  runtimeToken.value = ''
  clearTimeout(timer)
})

function runtimeEntries(entry: PluginEntry) {
  const ids = new Set(
    listing.value?.runtime?.bundles
      .find(bundle => bundle.name === entry.name)
      ?.rows.map(row => row.entryId)
      .filter(Boolean)
  )
  return listing.value?.runtime?.entries.filter(component => ids.has(component.entryId)) ?? []
}
function phaseName(phase: string | null) {
  const names: Record<string, string> = {
    pending: '等待中',
    loading: '加载中',
    active: '运行中',
    failed: '加载失败',
    unloading: '卸载中'
  }
  return phase ? (names[phase] ?? phase) : '未运行'
}
function requirementText(requirements: Record<string, string>) {
  return Object.entries(requirements)
    .map(([name, range]) => `${name} ${range}`)
    .join('；')
}
function closeVersions() {
  versionReads.invalidate()
  versionTarget.value = undefined
  versions.value = undefined
}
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
function checkVersions(entry: PluginEntry) {
  closeVersions()
  versionTarget.value = entry
  return versionReads.run(
    signal => pluginsApi.versions(entry.name, listing.value?.runtime?.id ?? '', signal),
    result => {
      versions.value = result
    },
    report
  )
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
