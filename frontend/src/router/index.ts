import { createRouter, createWebHistory, type RouteRecordSingleView } from 'vue-router'
import {
  cancelPendingScrollRestore,
  saveScrollPosition,
  scheduleScrollRestore,
  scrollKeyForRoute
} from '@/router/scrollMemory'

function page(name: string, component: RouteRecordSingleView['component'], path = '/' + name): RouteRecordSingleView {
  return { name, component, path, meta: { requiresAuth: true } }
}

const routes = [
  {
    path: '/',
    redirect: '/channels/messages'  // 默认跳转到 Messages
  },
  page('conversations', () => import('@/app/pages/ConversationWorkspace.vue')),
  page('usage-journal', () => import('@/features/usage-journal/views/UsageJournalView.vue')),
  page('request-logs', () => import('@/features/observability/views/RequestLogsView.vue'), '/logs'),
  page('groupchat', () => import('@/features/insights/groupchat/views/GroupchatView.vue')),
  page('blocked-logs', () => import('@/features/observability/views/BlockedLogsView.vue')),
  page('skills', () => import('@/app/pages/ExtensionsWorkspace.vue')),
  {
    path: '/mcp',
    name: 'mcp',
    redirect: { path: '/skills', query: { tab: 'mcp' } },
    meta: { requiresAuth: true }
  },
  page('opencode', () => import('@/features/clients/views/OpenCodeView.vue')),
  page('claude-code', () => import('@/features/clients/views/ClaudeCodeView.vue')),
  page('gpt', () => import('@/features/clients/views/GptView.vue')),
  page('pi-agent', () => import('@/features/clients/views/PiAgentView.vue')),
  page('dsh', () => import('@/features/clients/views/DshView.vue')),
  page('antigravity', () => import('@/features/clients/views/AntigravityView.vue')),
  page('settings', () => import('@/features/settings/views/SettingsView.vue')),
  { ...page('channels', () => import('@/features/channels/views/ChannelsView.vue'), '/channels/:type'), props: true }
]

const router = createRouter({
  history: createWebHistory(),  // 使用 HTML5 History 模式
  routes,
  scrollBehavior(_to, _from, savedPosition) {
    if (savedPosition) {
      cancelPendingScrollRestore()
      return savedPosition
    }
    return false
  }
})

router.beforeEach((to, from) => {
  if (from.matched.length > 0) {
    const fromKey = scrollKeyForRoute(from)
    const toKey = scrollKeyForRoute(to)
    if (fromKey !== toKey) {
      saveScrollPosition(fromKey)
    }
  }
})

router.afterEach((to, from) => {
  const fromKey = from.matched.length > 0 ? scrollKeyForRoute(from) : ''
  const toKey = scrollKeyForRoute(to)
  if (fromKey && fromKey === toKey) return
  scheduleScrollRestore(toKey, 0)
})

export default router
