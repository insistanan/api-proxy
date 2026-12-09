// 顶部导航与页面说明共用一份配置，路由组件仍由 router/index.ts 懒加载。
// 所有入口平铺在顶栏，一次点击即可到达；分组只用于视觉归类，不产生二级菜单。
export interface NavigationItem {
  label: string
  to: string
  description: string
}

export const navigationGroups: Array<{ key: string; label: string; items: NavigationItem[] }> = [
  {
    key: 'channels', label: '渠道协议',
    items: [
      { label: 'Messages', to: '/channels/messages', description: '管理 Claude Messages 入口的渠道与模型分组。' },
      { label: 'Responses', to: '/channels/responses', description: '管理 OpenAI Responses 入口的渠道与模型分组。' },
      { label: 'Gemini', to: '/channels/gemini', description: '管理 Gemini 入口的渠道与模型分组。' },
      { label: 'Chat', to: '/channels/chat', description: '管理 OpenAI Chat 入口的渠道与模型分组。' },
      { label: 'Images', to: '/channels/images', description: '管理图片生成入口的渠道与输出设置。' },
      { label: 'Embeddings', to: '/channels/embeddings', description: '管理向量嵌入入口的渠道与输出维度。' },
      { label: 'Decisions', to: '/channels/decisions', description: '管理决策入口的渠道与模型分组。' }
    ]
  },
  {
    key: 'activity', label: '运行观测',
    items: [
      { label: '用量', to: '/usage-journal', description: '查看每日用量、用量日历与森林成长。' },
      { label: '对话', to: '/conversations', description: '查看网关对话，以及五种客户端保存的本机会话。' },
      { label: '日志', to: '/logs', description: '按时间和入口筛选请求，查看正文及详细运行日志。' },
      { label: '拦截', to: '/blocked-logs', description: '查看内容安全检测与危险命令审批记录。' }
    ]
  },
  {
    key: 'clients', label: '客户端配置',
    items: [
      { label: 'Claude Code', to: '/claude-code', description: '连接代理，配置模型与 Claude Code 客户端选项。' },
      { label: 'GPT', to: '/gpt', description: '连接代理，管理 Codex 的模型与客户端配置。' },
      { label: 'Antigravity', to: '/antigravity', description: '管理 Antigravity CLI 配置、版本与 Gemini 代理连接。' },
      { label: 'OpenCode', to: '/opencode', description: '管理 OpenCode 服务商、模型与代理连接。' },
      { label: 'pi', to: '/pi-agent', description: '管理 pi-agent 服务商、模型与代理连接。' },
      { label: 'DSH', to: '/dsh', description: '管理 DSH 模型与代理连接。' }
    ]
  },
  {
    key: 'extensions', label: '工具与扩展',
    items: [
      { label: '拓展', to: '/skills', description: '统一管理 Skills、MCP、客户端插件与常用提示词。' },
      { label: '主人不在家', to: '/groupchat', description: '查看模型群聊，管理成员与发言设置。' }
    ]
  }
]

const navigationItems = navigationGroups.flatMap(group => group.items)

export const findNavigation = (path: string): NavigationItem | undefined =>
  navigationItems.find(item => item.to === path)
