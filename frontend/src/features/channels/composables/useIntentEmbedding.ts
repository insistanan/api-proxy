// 意图匹配的向量来源：本地模型状态检查、Embeddings 渠道选择与草稿中的向量配置映射。
import { computed, ref, type Ref } from 'vue'
import { apiErrorText } from '@/shared/services/http'
import type { EmbeddingProfile } from '@/types'
import { intentApi, type IntentConfig, type IntentOptions, type LocalStatus } from '@/features/channels/services/intent'

export function useIntentEmbedding(draft: Ref<IntentConfig | undefined>, options: Ref<IntentOptions>) {
  const localStatus = ref<LocalStatus>()
  const vectorChecking = ref(false)
  const vectorLoadError = ref('')
  const embeddingOptionsError = ref('')
  const localBusy = ref(false)
  const embeddingOptions = computed(() => options.value.embeddings.map(option => ({ ...option, kind: 'embeddings' })))
  const embeddingProfile = computed<EmbeddingProfile>({
    get: () => ({
      source: draft.value!.embeddingSource,
      channel: draft.value!.embeddingChannel,
      model: draft.value!.embeddingModel,
      modelVersion: draft.value!.embeddingVersion ?? '',
      queryPrefix: draft.value!.queryPrefix,
      examplePrefix: draft.value!.examplePrefix,
      timeoutMs: draft.value!.timeoutMs
    }),
    set: value => {
      if (draft.value)
        Object.assign(draft.value, {
          embeddingSource: value.source,
          embeddingChannel: value.channel,
          embeddingModel: value.model,
          embeddingVersion: value.modelVersion,
          queryPrefix: value.queryPrefix,
          examplePrefix: value.examplePrefix,
          timeoutMs: value.timeoutMs
        })
    }
  })
  function selectEmbeddingChannel(id: string) {
    if (!draft.value) return
    const option = options.value.embeddings.find(channel => channel.id === id)
    draft.value.embeddingModel = option?.defaultModel ?? ''
  }
  function useRemoteEmbedding() {
    if (!draft.value) return
    draft.value.embeddingSource = 'remote'
    if (options.value.embeddings.length === 1) {
      draft.value.embeddingChannel = options.value.embeddings[0]!.id
      selectEmbeddingChannel(draft.value.embeddingChannel)
    }
  }
  function updateLocalStatus(status: LocalStatus) {
    localStatus.value = status
    vectorLoadError.value = ''
    if (draft.value?.embeddingSource === 'local' && !draft.value.embeddingModel && status.ready) useLocalEmbedding()
  }
  function useLocalEmbedding() {
    if (!draft.value || !localStatus.value?.ready) return
    draft.value.embeddingSource = 'local'
    draft.value.embeddingChannel = ''
    draft.value.embeddingModel = localStatus.value.manifest.modelName
    draft.value.embeddingVersion = ''
    draft.value.queryPrefix = ''
    draft.value.examplePrefix = ''
  }
  function selectEmbeddingSource(source: 'local' | 'remote') {
    if (!draft.value) return
    draft.value.embeddingSource = source
    draft.value.embeddingChannel = ''
    draft.value.embeddingModel = ''
    draft.value.embeddingVersion = ''
    if (source === 'local' && localStatus.value?.ready) useLocalEmbedding()
  }
  async function checkVector(refreshChannels = false) {
    if (vectorChecking.value) return
    vectorChecking.value = true
    const results = await Promise.allSettled([intentApi.local(), ...(refreshChannels ? [intentApi.options()] : [])])
    const local = results[0]!
    if (local.status === 'fulfilled') {
      localStatus.value = local.value as LocalStatus
      localBusy.value = localStatus.value.busy
      vectorLoadError.value = ''
    } else vectorLoadError.value = apiErrorText(local.reason)
    if (refreshChannels) {
      const channels = results[1]!
      if (channels.status === 'fulfilled') {
        options.value = channels.value as IntentOptions
        embeddingOptionsError.value = ''
      } else embeddingOptionsError.value = apiErrorText(channels.reason)
    }
    vectorChecking.value = false
  }
  return {
    localStatus,
    localBusy,
    embeddingOptions,
    embeddingProfile,
    vectorChecking,
    vectorLoadError,
    embeddingOptionsError,
    checkVector,
    updateLocalStatus,
    useLocalEmbedding,
    selectEmbeddingSource,
    selectEmbeddingChannel,
    useRemoteEmbedding
  }
}
