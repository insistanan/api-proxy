import { ref } from 'vue'
import { apiRequest, ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'

export function useLoginSetup() {
  const auth = useAuthStore()
  const setupRequired = ref(false)
  const accessKeyRequired = ref(false)
  const loginKeyRequired = ref(true)
  const newLoginKey = ref('')
  const confirmLoginKey = ref('')

  const errorField = ref<'primary' | 'login' | 'confirm'>()
  function resetFields() {
    errorField.value = undefined
    newLoginKey.value = ''
    confirmLoginKey.value = ''
  }
  async function refreshStatus() {
    const status = await apiRequest<{ setupRequired: boolean; accessKeyRequired: boolean; loginKeyRequired: boolean }>(
      '/auth/status'
    )
    if (
      typeof status.setupRequired !== 'boolean' ||
      typeof status.accessKeyRequired !== 'boolean' ||
      typeof status.loginKeyRequired !== 'boolean' ||
      status.setupRequired !== (status.accessKeyRequired || status.loginKeyRequired)
    ) {
      throw new Error('登录状态接口返回无效数据')
    }
    setupRequired.value = status.setupRequired
    accessKeyRequired.value = status.accessKeyRequired
    loginKeyRequired.value = status.loginKeyRequired
  }

  async function setup(accessKey: string): Promise<string | null> {
    const key = newLoginKey.value
    errorField.value = 'primary'
    if (
      accessKeyRequired.value &&
      (!accessKey || [...accessKey].length > 256 || accessKey.trim() !== accessKey || /\p{Cc}/u.test(accessKey))
    ) {
      auth.setAuthError('代理 API 密钥不能为空、超过 256 个字符、含控制字符或首尾空格')
      return null
    }
    errorField.value = 'login'
    if (loginKeyRequired.value) {
      if ([...key].length < 12 || [...key].length > 256 || key.trim() !== key || /\p{Cc}/u.test(key)) {
        auth.setAuthError('新密码须为 12 至 256 个字符，不能含控制字符或首尾空格')
        return null
      }
      if (key !== confirmLoginKey.value) {
        errorField.value = 'confirm'
        auth.setAuthError('两次输入的浏览器密码不一致')
        return null
      }
    } else if (!key) {
      auth.setAuthError('请输入已有浏览器控制台密码')
      return null
    }
    if (key === accessKey) {
      auth.setAuthError('浏览器密码不能与代理 API 密钥相同')
      return null
    }
    errorField.value = undefined
    try {
      const result = await apiRequest<{ configured: boolean }>('/auth/setup', {
        method: 'POST',
        body: JSON.stringify({ accessKey, loginKey: key })
      })
      if (result.configured !== true) throw new Error('设置接口未确认保存结果，请刷新页面核对登录状态')
      setupRequired.value = false
      accessKeyRequired.value = false
      loginKeyRequired.value = false
      newLoginKey.value = ''
      confirmLoginKey.value = ''
      return key
    } catch (error) {
      if (error instanceof ApiError && (error.committed || error.status === 409)) {
        auth.setAuthKeyInput('')
        resetFields()
        await refreshStatus()
        throw new Error(
          error.committed ? '密码已写入，但持久化收尾失败。请使用浏览器密码登录，不要重复设置。' : error.message
        )
      }
      if (error instanceof ApiError && error.status === 401)
        errorField.value = accessKeyRequired.value ? 'login' : 'primary'
      throw error
    }
  }

  return {
    errorField,
    resetFields,
    setupRequired,
    accessKeyRequired,
    loginKeyRequired,
    newLoginKey,
    confirmLoginKey,
    refreshStatus,
    setup
  }
}
