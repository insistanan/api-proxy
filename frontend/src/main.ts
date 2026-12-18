import { createApp } from 'vue'
import { createPinia } from 'pinia'
import router from '@/router'
import App from '@/App.vue'
import '@/styles/index.css'
import { useAuthStore } from '@/shared/stores/auth'
import { persistPreferencesPlugin } from '@/shared/stores/preferences'
import { installTheme } from '@/shared/theme'

const app = createApp(App)

const pinia = createPinia()
pinia.use(persistPreferencesPlugin)

app.use(pinia)
app.onUnmount(installTheme(pinia))
app.use(router)

// 初始化 AuthStore（从 localStorage 恢复状态）
const authStore = useAuthStore()
authStore.initializeAuth()
window.addEventListener('storage', authStore.handleStorageChange)
app.onUnmount(() => window.removeEventListener('storage', authStore.handleStorageChange))

app.mount('#app')
