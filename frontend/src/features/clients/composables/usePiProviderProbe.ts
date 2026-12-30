import { ref, type Ref } from 'vue'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import type { PiAgentDiscoverResult, PiAgentProbeResult } from '@/types'
import { newModelDraft, type EditableProvider } from '@/features/clients/utils/piAgentDraft'

interface ProbePayload {
  baseUrl?: string
  apiKey?: string
  api?: string
}

export interface PiProbeService {
  test: (id: string, payload: ProbePayload) => Promise<PiAgentProbeResult>
  discover: (id: string, payload: ProbePayload) => Promise<PiAgentDiscoverResult>
}

function probeInput(provider: EditableProvider) {
  const baseUrl = provider.baseUrl.trim()
  if (!baseUrl) throw new Error('请先填写 Base URL')
  return { baseUrl, apiKey: provider.apiKey || undefined, api: provider.api || undefined }
}

interface ProbeOptions {
  selectedProvider: Ref<EditableProvider | null>
  service: PiProbeService
  blocked: () => boolean
  notify: (message: string, type?: 'success' | 'error') => void
  handleApiError: (error: unknown, fallback: string) => void
}
export function usePiProviderProbe({ selectedProvider, service, blocked, notify, handleApiError }: ProbeOptions) {
  const testing = ref(false)
  const discovering = ref(false)

  const testProvider = () => {
    const provider = selectedProvider.value
    if (!provider || blocked()) return
    return runWithBusy(
      testing,
      async () => {
        const result = await service.test(provider.id, probeInput(provider))
        if (result.success) {
          notify(`连通性测试通过（${result.latencyMs}ms，HTTP ${result.statusCode}）`)
        } else {
          notify(result.error || '连通性测试失败', 'error')
        }
      },
      error => {
        handleApiError(error, '连通性测试失败')
      }
    )
  }

  const discoverModels = () => {
    const provider = selectedProvider.value
    if (!provider || blocked()) return
    return runWithBusy(
      discovering,
      async () => {
        const result = await service.discover(provider.id, probeInput(provider))
        if (result.success && result.models?.length) {
          const existing = new Set(provider.models.map(m => m.id).filter(Boolean))
          for (const modelID of result.models) {
            if (existing.has(modelID)) continue
            provider.models.push(newModelDraft(modelID))
            existing.add(modelID)
          }
          notify(`发现 ${result.models.length} 个模型候选，已加入列表（未保存）`)
        } else {
          notify(result.error || '未发现任何模型', 'error')
        }
      },
      error => {
        handleApiError(error, '模型发现失败')
      }
    )
  }

  return { testing, discovering, testProvider, discoverModels }
}
