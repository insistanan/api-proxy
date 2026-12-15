import { runWithBusy } from '@/shared/composables/runWithBusy'
import { ref, watch, onScopeDispose, type Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import { fetchHealth } from '@/shared/services/health'
import { useToast } from '@/shared/composables/useToast'
import type { ApiTab } from '@/types'
import {
  formatDirectChannelBaseUrl,
  type DirectChannelSelection,
  type DirectChannelTarget
} from '@/features/clients/utils/directChannel'

export function useDirectChannelFill(
  target: DirectChannelTarget,
  blocked: () => boolean,
  apply: (selection: DirectChannelSelection) => void,
  onSuccess?: (message: string) => void
) {
  const { showToast } = useToast()
  const reportSuccess = onSuccess ?? ((message: string) => showToast(message, 'success'))
  return (selection: DirectChannelSelection) => {
    if (blocked()) return
    const { protocol, channel, baseUrl } = selection
    apply({ ...selection, baseUrl: formatDirectChannelBaseUrl(baseUrl, target, protocol, channel.useFullUrl) })
    reportSuccess(`已填入渠道「${channel.name}」的地址与密钥，保存后生效`)
  }
}

/**
 * 为客户端配置页提供「连接本代理」的共用逻辑。
 *
 * 用户选择 messages、responses、gemini 或 chat 对话协议后，
 * 页面默认填入本代理地址 http://localhost:{port}，端口从 /health 获取，
 * 地址也可以手动修改。模型列表从 /api/proxy-models 读取，再按所选协议筛选。
 *
 * 获取端口失败时明确报错，允许再次选择后重试。
 */

export interface QuickPickTypeOption {
  title: string
  value: ApiTab
}

/** 默认四协议选项 */
export const defaultQuickPickTypeOptions: QuickPickTypeOption[] = [
  { title: 'Messages', value: 'messages' },
  { title: 'Responses', value: 'responses' },
  { title: 'Gemini', value: 'gemini' },
  { title: 'Chat', value: 'chat' }
]

/** 端口缓存（模块级，多个配置页共享一次 /health 请求） */
let portFetchPromise: Promise<number> | null = null

/**
 * 只合并在途请求，完成后释放，避免服务重启后仍使用旧端口。
 */
export function fetchProxyPort(): Promise<number> {
  if (portFetchPromise) return portFetchPromise
  portFetchPromise = fetchHealth()
    .then(health => {
      if (typeof health.port === 'number' && Number.isInteger(health.port) && health.port > 0 && health.port <= 65535) {
        return health.port
      }
      throw new Error('健康接口未返回有效的代理端口')
    })
    .finally(() => {
      portFetchPromise = null
    })
  return portFetchPromise
}

/**
 * 获取本代理默认 Base URL（http://localhost:{port}）。
 * 端口读取失败由页面显示，不能生成猜测地址。
 */
export async function fetchProxyBaseUrl(): Promise<string> {
  const port = await fetchProxyPort()
  return `http://localhost:${port}`
}

export function useProxyConnection(apply: (url: string) => void, responsesEndpoint = false) {
  const connecting = ref(false)
  const defaultBaseUrl = ref('')
  const { showToast } = useToast()
  const resolve = async () => {
    const base = await fetchProxyBaseUrl()
    return responsesEndpoint ? `${base}/v1` : base
  }

  function preview() {
    void resolve()
      .then(url => {
        defaultBaseUrl.value = url
      })
      .catch(error => showToast(apiErrorText(error), 'warning'))
  }

  async function connect() {
    return runWithBusy(
      connecting,
      async () => {
        const url = await resolve()
        defaultBaseUrl.value = url
        apply(url)
        showToast(`已填入 ${url}，请核对代理 API 密钥后保存`, 'success')
      },
      error => {
        showToast(error instanceof Error ? error.message : '获取本代理地址失败', 'error')
      }
    )
  }

  return { connecting, defaultBaseUrl, preview, connect }
}

/**
 * 协议选择 composable。
 *
 * @param onTypeChange 获取代理地址后，同步更新当前客户端草稿
 */
export function useProxyProtocolPick(providerId: Ref<string>, onTypeChange: (type: ApiTab, baseUrl: string) => void) {
  const selectedType = ref<ApiTab | null>(null)
  const defaultBaseUrl = ref('')
  const loading = ref(false)
  const { showToast } = useToast()
  let revision = 0
  let disposed = false

  // 连接操作属于发起时的提供商；切换后丢弃未完成结果，并重新选择协议。
  watch(
    providerId,
    () => {
      revision++
      selectedType.value = null
      loading.value = false
    },
    { flush: 'sync' }
  )

  // 初始化默认 Base URL
  fetchProxyBaseUrl()
    .then(url => {
      if (!disposed) defaultBaseUrl.value = url
    })
    .catch(error => {
      if (!disposed) showToast(`读取代理端口失败：${error instanceof Error ? error.message : String(error)}`, 'error')
    })

  watch(
    selectedType,
    async type => {
      const current = ++revision
      if (!type) {
        loading.value = false
        return
      }
      loading.value = true
      try {
        const url = await fetchProxyBaseUrl()
        if (disposed || revision !== current) return
        defaultBaseUrl.value = url
        loading.value = false
        onTypeChange(type, url)
      } catch (error) {
        if (disposed || revision !== current) return
        selectedType.value = null
        showToast(`读取代理地址失败：${error instanceof Error ? error.message : String(error)}`, 'error')
      } finally {
        if (revision === current) loading.value = false
      }
    },
    { flush: 'sync' }
  )
  onScopeDispose(() => {
    disposed = true
    revision++
  })

  return {
    selectedType,
    defaultBaseUrl,
    loading
  }
}
