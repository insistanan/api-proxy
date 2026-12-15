<template>
  <div class="relative isolate min-h-dvh" :style="{ '--app-header-height': `${headerHeight}px` }">
    <ThemeBackground />
    <a
      class="fixed top-2 left-4 z-50 -translate-y-[160%] rounded-control bg-primary px-4 py-3 text-primary-foreground focus:translate-y-0"
      href="#main-content"
      @click.prevent="skipToContent"
      >跳转到主要内容</a
    >

    <!-- 自动认证加载提示：只在使用已保存密钥验证时显示 -->
    <UiOverlay
      :model-value="authStore.isAutoAuthenticating && !authStore.isInitialized"
      persistent
      class="items-center justify-center"
      scrim="black"
    >
      <UiCard class="p-6 text-center" max-width="400">
        <UiSpinner :size="64" :width="6" color="primary" class="mb-4" />
        <div class="text-lg mb-2">正在验证访问权限</div>
        <div class="text-sm text-muted-foreground">正在读取登录状态并验证保存的浏览器密码...</div>
      </UiCard>
    </UiOverlay>

    <UiDialog
      v-model="showAuthDialog"
      persistent
      max-width="480"
      :title="setupRequired ? (accessKeyRequired ? '完成首次配置' : '请设置新的浏览器控制台密码') : '登录浏览器控制台'"
    >
      <UiCard class="px-6 pt-7 pb-5">
        <div class="mb-5 flex items-center gap-3">
          <span class="grid size-9 shrink-0 place-items-center rounded-control bg-primary/10 text-primary"
            ><UiIcon size="22">mdi-api</UiIcon></span
          >
          <div>
            <h1 class="text-lg font-semibold tracking-tight">API Proxy</h1>
            <p class="mt-1 text-sm text-muted-foreground">
              {{
                setupRequired
                  ? accessKeyRequired
                    ? '填写代理 API 密钥和独立的浏览器密码'
                    : '请设置新的浏览器控制台密码'
                  : '输入 PROXY_LOGIN_KEY 登录管理控制台'
              }}
            </p>
          </div>
        </div>

        <div class="p-0">
          <UiAlert v-if="authStore.authError && !errorField" type="error" class="mb-4">
            {{ authStore.authError }}
          </UiAlert>

          <UiAlert v-if="setupRequired" type="info" class="mb-4">
            {{
              accessKeyRequired
                ? loginKeyRequired
                  ? '请先填写代理 API 密钥和独立的浏览器密码。配置完成前代理请求不可用。'
                  : '请填写新的代理 API 密钥，并输入已有浏览器密码验证身份。'
                : '请验证原代理密钥，再设置独立的浏览器密码。已有代理 API 可继续使用。'
            }}保存后会写入服务器 .env 并立即生效。
            <p class="mt-2">默认端口为 3000。如需修改，请手动编辑服务器 .env 中的 PORT，然后重启服务。</p>
          </UiAlert>
          <UiForm :disabled="authStore.authLoading" @input="clearFieldError" @submit.prevent="submitAuth">
            <UiInput
              v-model="authStore.authKeyInput"
              :label="
                setupRequired
                  ? accessKeyRequired
                    ? '设置代理 API 密钥 (PROXY_ACCESS_KEY)'
                    : '原代理 API 密钥 (PROXY_ACCESS_KEY)'
                  : '浏览器控制台密码 (PROXY_LOGIN_KEY)'
              "
              type="password"
              password-toggle
              :autocomplete="setupRequired && accessKeyRequired ? 'new-password' : 'current-password'"
              prepend-inner-icon="mdi-key"
              :error-messages="errorField === 'primary' ? authStore.authError : ''"
              data-auth-field="primary"
              required
              autofocus
            />

            <template v-if="setupRequired">
              <UiInput
                v-model="newLoginKey"
                data-auth-field="login"
                :error-messages="errorField === 'login' ? authStore.authError : ''"
                class="mt-3"
                :label="loginKeyRequired ? '新浏览器密码 (PROXY_LOGIN_KEY)' : '已有浏览器密码 (PROXY_LOGIN_KEY)'"
                type="password"
                password-toggle
                :autocomplete="loginKeyRequired ? 'new-password' : 'current-password'"
                :hint="
                  loginKeyRequired
                    ? '密码要求：12–256 个字符，不能含控制字符或首尾空格，且不能与代理 API 密钥相同。'
                    : '验证已有密码后补齐代理密钥'
                "
                persistent-hint
                required
              />
              <UiInput
                v-if="loginKeyRequired"
                v-model="confirmLoginKey"
                data-auth-field="confirm"
                :error-messages="errorField === 'confirm' ? authStore.authError : ''"
                class="mt-3"
                label="确认新浏览器密码"
                type="password"
                password-toggle
                autocomplete="new-password"
                required
              />
            </template>
            <UiButton
              type="submit"
              color="primary"
              variant="flat"
              block
              size="large"
              class="mt-4"
              :loading="authStore.authLoading"
            >
              {{ setupRequired ? '保存配置并进入' : '登录控制台' }}
            </UiButton>
          </UiForm>
          <div class="mt-4 flex items-center justify-center gap-1.5 text-[13px] text-muted-foreground">
            <UiIcon size="15">mdi-shield-alert</UiIcon>
            <span>浏览器记住登录密码；客户端 API 使用代理密钥</span>
          </div>
        </div>
      </UiCard>
    </UiDialog>

    <AppHeader @height-change="headerHeight = $event">
      <AppBrand />
      <div id="header-return" class="empty:hidden shrink-0"></div>

      <AppNavigation v-if="isAuthenticated" />
      <span v-else class="flex-1"></span>

      <div class="header-tools">
        <VersionBadge class="header-version" />
        <div class="header-utility-group" role="group" aria-label="界面与账户">
          <UiTooltip text="设置" location="bottom">
            <template #activator>
              <UiButton
                icon="mdi-cog"
                variant="text"
                size="small"
                class="header-tool"
                :class="{ 'is-current': route.name === 'settings' }"
                data-header-hit
                to="/settings"
                :aria-current="route.name === 'settings' ? 'page' : undefined"
                aria-label="设置"
              />
            </template>
          </UiTooltip>
          <ThemeTrigger />
          <NotificationCenter v-if="isAuthenticated" />
          <UiButton
            v-if="isAuthenticated"
            class="header-tool header-logout"
            data-header-hit
            icon="mdi-logout"
            variant="text"
            size="small"
            title="注销"
            aria-label="注销"
            @click="handleLogout"
          />
        </div>
      </div>
    </AppHeader>

    <main id="main-content" class="relative min-w-0" tabindex="-1">
      <div
        class="mx-auto w-full max-w-[1680px] px-3 pt-(--app-content-gap) pb-20 [--app-content-gap:12px] md:px-5 md:[--app-content-gap:16px] xl:px-7"
      >
        <!-- 认证后直接挂载目标页面，让懒加载与首屏请求立即开始。 -->
        <router-view v-if="isAuthenticated" v-slot="{ Component }">
          <div :key="`${authStore.generation}:${route.path}`" class="motion-safe:animate-app-page">
            <component :is="Component" />
          </div>
        </router-view>
      </div>
    </main>

    <Teleport to="body">
      <div
        class="toast-stack pointer-events-none fixed left-4 z-[200030] flex max-h-[30dvh] w-[min(420px,calc(100vw_-_2rem))] flex-col gap-2 overflow-hidden [top:calc(var(--app-header-height,_56px)_+_12px)]"
      >
        <UiSnackbar v-for="toast in toasts" :key="toast.id" v-model="toast.show" :color="toast.type" stacked>
          <div class="flex items-start">
            <UiIcon class="mr-3 shrink-0">{{ toastIcons[toast.type] }}</UiIcon
            ><span class="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{{ toast.message }}</span>
          </div>
        </UiSnackbar>
      </div>
    </Teleport>

    <!-- 危险命令 AI 闸门：全局待确认通知（轮询 + 声音 + 浏览器系统通知） -->
    <GatePendingNotification v-if="isAuthenticated" :key="authStore.generation" />
    <ForestReminder v-if="isAuthenticated" />
    <JsonViewerDrawer v-if="isAuthenticated" />
    <AppQuickActions v-if="isAuthenticated" />
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSnackbar from '@/shared/ui/feedback/Snackbar.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiForm from '@/shared/ui/form/Form.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'
import UiOverlay from '@/shared/ui/overlay/Overlay.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
// 应用壳：认证、顶栏导航、主题与全局反馈。业务页面的内容与数据刷新由各自的视图负责。
import { onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppHeader from '@/app/layout/AppHeader.vue'
import AppBrand from '@/app/layout/AppBrand.vue'
import AppNavigation from '@/app/layout/AppNavigation.vue'
import AppQuickActions from '@/app/layout/AppQuickActions.vue'
import NotificationCenter from '@/shared/components/feedback/NotificationCenter.vue'
import VersionBadge from '@/app/layout/VersionBadge.vue'
import ThemeTrigger from '@/shared/theme/components/ThemeTrigger.vue'
import ThemeBackground from '@/shared/theme/components/ThemeBackground.vue'
import JsonViewerDrawer from '@/shared/components/data/JsonViewerDrawer.vue'
import GatePendingNotification from '@/features/observability/components/GatePendingNotification.vue'
import ForestReminder from '@/features/usage-journal/forest/ForestReminder.vue'
import { useSkillTranslationMonitor } from '@/features/extensions/skills/composables/translationBatch'
import { useAuthFlow } from '@/app/useAuthFlow'
import { toastIcons, useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'

useSkillTranslationMonitor()
const route = useRoute()
const authStore = useAuthStore()
const { toasts, showToast } = useToast()

function skipToContent() {
  const main = document.getElementById('main-content')
  main?.focus({ preventScroll: true })
  main?.scrollIntoView({ block: 'start' })
}

const headerHeight = ref(56)
// 浮层传送到 body 后仍使用实际顶栏高度，避免气泡遮住账户按钮。
watch(headerHeight, height => document.documentElement.style.setProperty('--app-header-height', `${height}px`), {
  immediate: true
})

// 认证流程由 useAuthFlow 编排（R5，方案 8.1），状态本体在 authStore。
const {
  errorField,
  isAuthenticated,
  showAuthDialog,
  setupRequired,
  accessKeyRequired,
  loginKeyRequired,
  newLoginKey,
  confirmLoginKey,
  autoAuthenticate,
  handleAuthSubmit,
  handleLogout
} = useAuthFlow(showToast)

function clearFieldError() {
  if (errorField.value) authStore.setAuthError('')
  errorField.value = undefined
}
watch(
  () => [authStore.authLoading, authStore.authError, errorField.value],
  () => {
    if (!authStore.authLoading && authStore.authError && errorField.value) {
      document.querySelector<HTMLInputElement>(`[data-auth-field="${errorField.value}"]`)?.focus()
    }
  },
  { flush: 'post' }
)

const submitAuth = () => {
  if (!authStore.authLoading) void handleAuthSubmit()
}

onMounted(() => {
  // 有保存的密钥时先显示验证遮罩，避免登录框闪现；没有则直接显示登录框。
  const hasSavedKey = !!authStore.apiKey
  authStore.setAutoAuthenticating(hasSavedKey)
  authStore.setInitialized(false)
  void autoAuthenticate()
})
</script>
