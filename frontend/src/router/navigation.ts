// 顶部导航与页面说明共用一份配置，路由组件仍由 router/index.ts 懒加载。
interface NavigationItem {
  label: string
  to: string
  aliases?: string[]
  description: string
}

export interface NavigationGroup {
  key: string
  label: string
  defaultTo: string
  items: NavigationItem[]
}

export const navigationGroups: NavigationGroup[] = [
  {
    key: 'channels',
    label: '渠道协议',
    defaultTo: '/channels/messages',
    items: [
      { label: 'Messages', to: '/channels/messages', description: '管理 Claude Messages 入口的渠道与模型分组。' },
      { label: 'Responses', to: '/channels/responses', description: '管理 OpenAI Responses 入口的渠道与模型分组。' },
      { label: 'Gemini', to: '/channels/gemini', description: '管理 Gemini 入口的渠道与模型分组。' },
      { label: 'Chat', to: '/channels/chat', description: '管理 OpenAI Chat 入口的渠道与模型分组。' },
      { label: 'Images', to: '/channels/images', description: '管理图片生成入口的渠道与输出设置。' },
      { label: 'Embeddings', to: '/channels/embeddings', description: '管理向量嵌入入口的渠道与输出维度。' },
      { label: 'Decisions', to: '/channels/decisions', description: '管理决策入口的渠道与模型分组。' },
      { label: 'Search', to: '/channels/search', description: '管理联网搜索和网页正文读取渠道。' }
    ]
  },
  {
    key: 'activity',
    label: '运行观测',
    defaultTo: '/logs',
    items: [
      { label: '用量', to: '/usage-journal', description: '查看每日用量、用量日历与森林成长。' },
      { label: '对话', to: '/conversations', description: '查看网关对话，以及五种客户端保存的本机会话。' },
      { label: '日志', to: '/logs', description: '按时间和入口筛选请求，查看正文及详细运行日志。' },
      { label: '拦截', to: '/blocked-logs', description: '查看内容安全检测与危险命令审批记录。' }
    ]
  },
  {
    key: 'clients',
    label: '客户端配置',
    defaultTo: '/gpt',
    items: [
      { label: 'Claude Code', to: '/claude-code', description: '连接代理，配置模型与 Claude Code 客户端选项。' },
      { label: 'GPT', to: '/gpt', description: '连接代理，管理 Codex 的模型与客户端配置。' },
      { label: 'Antigravity', to: '/antigravity', description: '管理 Antigravity CLI 配置、版本与 Gemini 代理连接。' },
      { label: 'OpenCode', to: '/opencode', description: '管理 OpenCode 服务商、模型与代理连接。' },
      {
        label: 'Pi',
        to: '/pi-agent',
        aliases: ['/pi-roam'],
        description: '管理 Pi 与 Pi Roam 服务商、模型与代理连接。'
      },
      { label: 'DSH', to: '/dsh', description: '管理 DSH 模型与代理连接。' }
    ]
  },
  {
    key: 'extensions',
    label: '工具与扩展',
    defaultTo: '/skills',
    items: [
      { label: 'SKILLS', to: '/skills', description: '发现、安装并管理各客户端使用的技能。' },
      { label: 'MCP', to: '/mcp', description: '管理工具服务器，并按客户端启用与分发。' },
      { label: '插件', to: '/plugins', description: '查看已安装插件、浏览推荐及管理市场源。' },
      { label: '提示词', to: '/prompts', description: '保存、整理、分享和导入常用提示词。' },
      { label: '智能体编排', to: '/agent-flow', description: '编排工作区、智能体与任务画布，实时查看并发运行进展。' },
      { label: '备忘录', to: '/memo', description: '记录文本和附件，按状态整理待办事项。' },
      { label: '主人不在家', to: '/groupchat', description: '查看模型群聊，管理成员与发言设置。' }
    ]
  }
]

const navigationItems = navigationGroups.flatMap(group => group.items)

export const matchesNavigation = (item: NavigationItem, path: string): boolean =>
  item.to === path || item.aliases?.includes(path) === true

export const findNavigation = (path: string): NavigationItem | undefined =>
  navigationItems.find(item => matchesNavigation(item, path))
