// API 密钥列表的增删、排序、复制与掩码展示；直接操作传入的表单草稿。
import { ref } from 'vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import type { ChannelFormState } from '@/features/channels/composables/useChannelEditor'

export function useChannelApiKeys(form: ChannelFormState) {
  const { copyText } = useClipboard()

  // 新API密钥输入
  const newApiKey = ref('')

  // 密钥重复检测状态
  const apiKeyError = ref('')
  const duplicateKeyIndex = ref(-1)

  // 复制功能相关状态
  const copiedKeyIndex = ref<number | null>(null)

  const addApiKey = () => {
    const key = newApiKey.value.trim()
    if (!key) return

    // 重置错误状态
    apiKeyError.value = ''
    duplicateKeyIndex.value = -1

    // 检查是否与现有密钥重复
    const duplicateIndex = form.apiKeys.indexOf(key)
    if (duplicateIndex !== -1) {
      apiKeyError.value = '该密钥已存在'
      duplicateKeyIndex.value = duplicateIndex
      // 清除输入框，让用户重新输入
      newApiKey.value = ''
      return
    }

    // 直接存储原始密钥
    form.apiKeys.push(key)
    newApiKey.value = ''
  }

  // 处理 API 密钥输入事件
  const handleApiKeyInput = () => {
    apiKeyError.value = ''
    duplicateKeyIndex.value = -1
  }

  const removeApiKey = (index: number) => {
    const [key] = form.apiKeys.splice(index, 1)
    delete form.apiKeyNames[key]
    form.disabledApiKeys = form.disabledApiKeys.filter(value => value !== key)

    // 如果删除的是当前高亮的重复密钥，清除高亮状态
    if (duplicateKeyIndex.value === index) {
      duplicateKeyIndex.value = -1
      apiKeyError.value = ''
    } else if (duplicateKeyIndex.value > index) {
      // 如果删除的密钥在高亮密钥之前，调整高亮索引
      duplicateKeyIndex.value--
    }
  }

  const moveApiKey = (from: number, to: number) => {
    if (from < 0 || from >= form.apiKeys.length || from === to) return
    const [key] = form.apiKeys.splice(from, 1)
    form.apiKeys.splice(to, 0, key)
    duplicateKeyIndex.value = -1
    copiedKeyIndex.value = null
  }
  const moveApiKeyToTop = (index: number) => moveApiKey(index, 0)
  const moveApiKeyToBottom = (index: number) => moveApiKey(index, form.apiKeys.length - 1)

  let copyResetTimer: ReturnType<typeof setTimeout> | undefined
  // 复制失败保留明确反馈，不把未成功的复制显示为成功。
  const copyApiKey = async (key: string, index: number) => {
    if (!(await copyText(key))) {
      apiKeyError.value = '复制密钥失败，请检查浏览器剪贴板权限'
      return
    }
    copiedKeyIndex.value = index

    if (copyResetTimer) clearTimeout(copyResetTimer)
    copyResetTimer = setTimeout(() => {
      copiedKeyIndex.value = null
    }, 2000)
  }

  const maskApiKey = (key: string): string => {
    if (key.length <= 10) return key.slice(0, 3) + '***' + key.slice(-2)
    return key.slice(0, 8) + '***' + key.slice(-5)
  }

  // 打开弹窗时清理密钥错误与复制反馈。
  const resetKeyFeedback = () => {
    apiKeyError.value = ''
    copiedKeyIndex.value = null
    if (copyResetTimer) clearTimeout(copyResetTimer)
    duplicateKeyIndex.value = -1
  }

  // 卸载时清理未完成的复制提示定时器。
  const clearCopyTimer = () => {
    if (copyResetTimer) clearTimeout(copyResetTimer)
  }

  return {
    newApiKey,
    apiKeyError,
    duplicateKeyIndex,
    copiedKeyIndex,
    addApiKey,
    handleApiKeyInput,
    removeApiKey,
    moveApiKeyToTop,
    moveApiKeyToBottom,
    copyApiKey,
    maskApiKey,
    resetKeyFeedback,
    clearCopyTimer
  }
}
