// 应用层组合认证和受保护数据；shared 不反向依赖业务 Store。
import { computed, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { useToast } from '@/shared/composables/useToast'
import { useChannelStore } from '@/features/channels/stores/channel'
import { useDialogStore } from '@/features/channels/stores/dialog'
import { useModelAvailabilityStore } from '@/features/channels/stores/modelAvailability'
import { useLogsStore } from '@/features/observability/stores/logs'
import { useUsageJournal } from '@/features/usage-journal/store'
import { useForest } from '@/features/usage-journal/forest/store'
import { ApiError } from '@/shared/services/http'
import { channelApiByType } from '@/features/channels'
import { clearAllScrollPositions } from '@/router/scrollMemory'
import { useJsonViewerDrawer } from '@/shared/composables/useJsonViewerDrawer'
import { closeAllMenus } from '@/shared/ui/overlay/context'
import { useLoginSetup } from '@/app/useLoginSetup'

export const MAX_AUTH_ATTEMPTS = 5

export function useAuthFlow(notify: (message: string, type: 'success' | 'error' | 'warning' | 'info') => void) {
  const authStore = useAuthStore()
  const loginSetup = useLoginSetup()
  const channelStore = useChannelStore()
  const dialogStore = useDialogStore()
  const availability = useModelAvailabilityStore()
  const logs = useLogsStore()
  const journal = useUsageJournal()
  const forest = useForest()
  const { clearToasts } = useToast()
  const isAuthenticated = computed(() => authStore.isAuthenticated)
  const showAuthDialog = computed({
    get: () => authStore.isInitialized && !isAuthenticated.value && !authStore.isAutoAuthenticating,
    set: () => {} // 认证对话框仅由会话状态关闭。
  })

  watch(
    () => authStore.generation,
    () => {
      loginSetup.resetFields()
      clearAllScrollPositions()
      closeAllMenus()
      useJsonViewerDrawer().close()
      clearToasts()
      channelStore.clearChannels()
      dialogStore.resetDialogState()
      availability.reset()
      logs.reset()
      journal.reset()
      forest.reset()
    },
    { flush: 'sync' }
  )

  async function verify(key: string, automatic: boolean) {
    authStore.setApiKey(key)
    const generation = authStore.generation
    authStore.setAuthLoading(true)
    authStore.setAuthError('')
    try {
      const channels = await channelApiByType('messages').getChannels()
      if (!Array.isArray(channels.channels)) throw new Error('认证接口返回的渠道列表格式无效')
      if (generation !== authStore.generation) return false
      if (!authStore.confirmAuthentication(generation)) return false
      authStore.setAuthKeyInput('')
      return true
    } catch (error) {
      if (generation !== authStore.generation) return false
      if (error instanceof ApiError && error.status === 401) {
        try {
          authStore.rejectAuthentication(automatic, MAX_AUTH_ATTEMPTS)
        } catch (storageError) {
          authStore.setAuthError(
            '浏览器密码验证失败；' + (storageError instanceof Error ? storageError.message : String(storageError))
          )
          return false
        }
        loginSetup.errorField.value = 'primary'
        if (authStore.authAttempts >= MAX_AUTH_ATTEMPTS) {
          authStore.setAuthError('认证尝试次数过多，请在 5 分钟后重试')
        } else {
          authStore.setAuthError(
            automatic
              ? '保存的浏览器密码已失效，请重新输入'
              : '浏览器密码验证失败（剩余 ' + (MAX_AUTH_ATTEMPTS - authStore.authAttempts) + ' 次）'
          )
        }
      } else {
        authStore.setAuthError('无法验证浏览器密码：' + (error instanceof Error ? error.message : String(error)))
      }
      return false
    } finally {
      if (generation === authStore.generation) {
        authStore.setAuthLoading(false)
        authStore.setAutoAuthenticating(false)
        authStore.setInitialized(true)
      }
    }
  }

  async function autoAuthenticate() {
    authStore.setAutoAuthenticating(true)
    try {
      await loginSetup.refreshStatus()
      if (loginSetup.setupRequired.value) authStore.setAuthKeyInput('')
      if (!loginSetup.setupRequired.value && authStore.apiKey) return await verify(authStore.apiKey, true)
    } catch (error) {
      authStore.setAuthError('无法读取登录状态：' + (error instanceof Error ? error.message : String(error)))
    } finally {
      authStore.setAutoAuthenticating(false)
      authStore.setInitialized(true)
    }
    return false
  }
  async function handleAuthSubmit() {
    if (authStore.authLoading) return
    loginSetup.errorField.value = undefined
    const key = authStore.authKeyInput
    if (!key) {
      loginSetup.errorField.value = 'primary'
      authStore.setAuthError(loginSetup.setupRequired.value ? '请输入代理 API 密钥' : '请输入浏览器密码')
      return
    }
    const remaining = authStore.lockoutSeconds()
    if (remaining) {
      authStore.setAuthError('认证尝试次数过多，请在 ' + remaining + ' 秒后重试')
      return
    }
    try {
      authStore.clearExpiredLockout()
    } catch (error) {
      authStore.setAuthError(error instanceof Error ? error.message : String(error))
      return
    }
    authStore.setAuthLoading(true)
    authStore.setAuthError('')
    try {
      const previous = [loginSetup.accessKeyRequired.value, loginSetup.loginKeyRequired.value]
      await loginSetup.refreshStatus()
      if (previous[0] !== loginSetup.accessKeyRequired.value || previous[1] !== loginSetup.loginKeyRequired.value) {
        loginSetup.resetFields()
        authStore.setAuthKeyInput('')
        authStore.setAuthError('登录要求已变化，请按当前字段重新填写')
        return
      }
      if (loginSetup.setupRequired.value) {
        const loginKey = await loginSetup.setup(key)
        if (loginKey) {
          authStore.setAuthKeyInput(loginKey)
          await verify(loginKey, false)
        }
      } else {
        await verify(key, false)
      }
    } catch (error) {
      authStore.setAuthError(error instanceof Error ? error.message : String(error))
    } finally {
      authStore.setAuthLoading(false)
    }
  }
  function handleLogout() {
    authStore.clearAuth()
    authStore.setAutoAuthenticating(false)
    authStore.setInitialized(true)
    notify('已注销', 'info')
  }
  return {
    errorField: loginSetup.errorField,
    isAuthenticated,
    showAuthDialog,
    autoAuthenticate,
    handleAuthSubmit,
    handleLogout,
    setupRequired: loginSetup.setupRequired,
    accessKeyRequired: loginSetup.accessKeyRequired,
    loginKeyRequired: loginSetup.loginKeyRequired,
    newLoginKey: loginSetup.newLoginKey,
    confirmLoginKey: loginSetup.confirmLoginKey
  }
}
