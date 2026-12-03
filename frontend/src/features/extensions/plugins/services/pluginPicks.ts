import type { PluginAgent } from '@/types/agent-plugins'

interface PluginPick {
  name: string
  ids: readonly string[]
  category: string
  description: string
  href: string
}

const claudePick = (name: string, category: string, description: string): PluginPick => ({
  name,
  ids: [`${name}@claude-plugins-official`, `${name}@anthropic-plugin-directory`],
  category,
  description,
  href: `https://github.com/anthropics/claude-plugins-official/tree/main/plugins/${name}`
})

const codexPick = (name: string, category: string, description: string): PluginPick => ({
  name,
  ids: [`${name}@openai-primary-runtime`],
  category,
  description,
  href: 'https://developers.openai.com/codex'
})

const piPick = (name: string, category: string, description: string): PluginPick => ({
  name,
  ids: [`npm:${name}`],
  category,
  description,
  href: `https://www.npmjs.com/package/${name}`
})

export const pluginPicks: Partial<Record<PluginAgent, readonly PluginPick[]>> = {
  claude: [
    claudePick('frontend-design', '前端设计', '帮助设计和实现页面界面。'),
    claudePick('skill-creator', '技能开发', '创建、改进和评估 Claude Code Skills。'),
    claudePick('claude-md-management', '项目说明', '检查并维护项目的 CLAUDE.md。')
  ],
  codex: [
    codexPick('documents', '文档', '创建、编辑和检查 Word 文档。'),
    codexPick('spreadsheets', '表格', '分析数据，编辑带公式和图表的工作簿。'),
    codexPick('presentations', '演示文稿', '创建、修改和检查幻灯片。')
  ],
  pi: [
    piPick('pi-subagents', '任务拆分', '把独立任务交给子代理，可分别跟踪执行。'),
    piPick('pi-web-access', '网页资料', '给 pi 添加网页读取与搜索入口。'),
    piPick('pi-mcp-adapter', '工具接入', '通过 MCP 使用外部工具服务器。')
  ]
}
