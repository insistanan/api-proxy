import { createRouter, createWebHistory } from 'vue-router'
import {
  cancelPendingScrollRestore,
  saveScrollPosition,
  scheduleScrollRestore,
  scrollKeyForRoute
} from '@/router/scrollMemory'

const routes = [
  {
    path: '/',
    redirect: '/channels/messages'  // 默认跳转到 Messages
  },
  {
    path: '/conversations',
    name: 'conversations',
    component: () => import('@/app/pages/ConversationWorkspace.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/usage-journal',
    name: 'usage-journal',
    component: () => import('@/features/usage-journal/views/UsageJournalView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/logs',
    name: 'request-logs',
    component: () => import('@/features/observability/views/RequestLogsView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/groupchat',
    name: 'groupchat',
    component: () => import('@/features/insights/groupchat/views/GroupchatView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/blocked-logs',
    name: 'blocked-logs',
    component: () => import('@/features/observability/views/BlockedLogsView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/skills',
    name: 'skills',
    component: () => import('@/app/pages/ExtensionsWorkspace.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/mcp',
    name: 'mcp',
    redirect: { path: '/skills', query: { tab: 'mcp' } },
    meta: { requiresAuth: true }
  },
  {
    path: '/opencode',
    name: 'opencode',
    component: () => import('@/features/clients/views/OpenCodeView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/claude-code',
    name: 'claude-code',
    component: () => import('@/features/clients/views/ClaudeCodeView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/gpt',
    name: 'gpt',
    component: () => import('@/features/clients/views/GptView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/pi-agent',
    name: 'pi-agent',
    component: () => import('@/features/clients/views/PiAgentView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/dsh',
    name: 'dsh',
    component: () => import('@/features/clients/views/DshView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/antigravity',
    name: 'antigravity',
    component: () => import('@/features/clients/views/AntigravityView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/settings',
    name: 'settings',
    component: () => import('@/features/settings/views/SettingsView.vue'),
    meta: { requiresAuth: true }
  },
  {
    path: '/channels/:type',  // 协议参数由 ChannelsView 校验，包含 images
    name: 'channels',
    component: () => import('@/features/channels/views/ChannelsView.vue'),  // 懒加载
    props: true,  // 将路由参数作为 props 传递
    meta: { requiresAuth: true }
  }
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
