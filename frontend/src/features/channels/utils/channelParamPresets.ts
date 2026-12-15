import type { ParameterPreset } from '@/shared/components/data/ParameterEditor.vue'

const preset = (key: string, title: string, description: string, values: string[]): ParameterPreset => ({
  key,
  title,
  description,
  values
})
const temperature = preset(
  'temperature',
  '采样温度',
  '控制随机性，越低越稳定。常见范围 0–2，具体支持范围由上游模型决定；通常只调整 temperature 或 top_p 之一。',
  ['0', '0.2', '0.7', '1', '1.5', '2']
)
const topP = preset('top_p', '核采样概率', '取值 0–1，限制参与采样的累计概率。通常与 temperature 二选一调整。', [
  '0.1',
  '0.5',
  '0.9',
  '1'
])
const maxTokens = preset(
  'max_tokens',
  '输出 token 上限',
  '正整数，限制输出长度；可用上限由模型决定。部分模型改用 max_completion_tokens。',
  ['1024', '2048', '4096', '8192', '16384']
)
const seed = preset('seed', '采样种子', '整数，用于尽量复现采样结果；相同种子不保证输出完全一致，部分上游不支持。', [
  '0',
  '42',
  '1234'
])
const frequency = preset(
  'frequency_penalty',
  '重复频率惩罚',
  '常见范围 -2–2，正数减少高频 token 的重复；模型支持情况以供应商为准。',
  ['-1', '0', '0.5', '1', '2']
)
const presence = preset(
  'presence_penalty',
  '话题重复惩罚',
  '常见范围 -2–2，正数鼓励引入新话题；模型支持情况以供应商为准。',
  ['-1', '0', '0.5', '1', '2']
)
const toolChoice = preset(
  'tool_choice',
  '工具选择策略',
  'auto 由模型决定，none 禁用工具，required 要求调用工具。指定具体工具需按上游格式输入 JSON 对象。',
  ['auto', 'none', 'required']
)
const user = preset('user', '终端用户标识', '供应商用于滥用检测的用户标识，建议使用匿名值，避免填写个人信息。', [])

const compatibleEffort = preset(
  'reasoning_effort',
  '兼容接口思考强度',
  '只在上游接受顶层 reasoning_effort 时使用。与 output_config.effort 二选一，可在请求详情核对出站值。',
  ['low', 'high', 'max']
)
const clearThinking = preset(
  'thinking.clear_thinking',
  '清除历史思考',
  '仅适用于支持此选项的兼容接口。false 请求上游保留已回传的历史思考，无法恢复客户端漏传的内容。',
  ['false', 'true']
)
const chat: ParameterPreset[] = [
  temperature,
  topP,
  maxTokens,
  compatibleEffort,
  clearThinking,
  preset('max_completion_tokens', '生成 token 上限', '正整数，部分模型使用该字段，可能同时计入推理与可见输出 token。', [
    '1024',
    '4096',
    '8192',
    '16384'
  ]),
  frequency,
  presence,
  preset('stop', '停止字符串', '字符串或字符串数组；常见接口最多 4 个，部分推理模型不支持。数组需使用合法 JSON。', [
    '["END"]',
    '["STOP", "DONE"]'
  ]),
  seed,
  preset('n', '候选数量', '正整数，生成多个候选可能增加费用，部分模型仅支持 1。', ['1', '2', '3', '4']),
  preset(
    'response_format',
    '输出格式',
    'JSON 对象。json_object 要求 JSON 输出；json_schema 需自行补全 schema 并确认模型支持。',
    ['{"type":"text"}', '{"type":"json_object"}']
  ),
  toolChoice,
  preset('parallel_tool_calls', '并行工具调用', '布尔值，控制一次回复是否允许多个工具调用，需模型支持。', [
    'true',
    'false'
  ]),
  preset('logprobs', '输出对数概率', '布尔值，返回输出 token 的对数概率，需模型支持。', ['true', 'false']),
  preset('top_logprobs', '候选概率数量', '常见范围 0–20 的整数，需要同时启用 logprobs。', ['0', '1', '5', '10', '20']),
  preset(
    'logit_bias',
    'token 概率偏置',
    'JSON 对象：token ID 映射到偏置数值；通常范围 -100–100，token ID 取决于模型词表。',
    ['{}']
  ),
  user
]
const responses: ParameterPreset[] = [
  temperature,
  topP,
  preset('max_output_tokens', '输出 token 上限', '正整数，限制生成 token 数；可能包含推理 token，上限由模型决定。', [
    '1024',
    '4096',
    '8192',
    '16384'
  ]),
  preset('text.format', '文本输出格式', 'JSON 对象，控制纯文本或 JSON 输出；json_schema 需自行填写完整 schema。', [
    '{"type":"text"}',
    '{"type":"json_object"}'
  ]),
  preset('text.verbosity', '回答详细程度', '支持该选项的模型可选 low、medium、high；并非所有模型支持。', [
    'low',
    'medium',
    'high'
  ]),
  toolChoice,
  preset('parallel_tool_calls', '并行工具调用', '布尔值，控制是否允许并行调用工具，需模型支持。', ['true', 'false']),
  preset('store', '上游保存响应', '布尔值，控制供应商是否保存响应；是否可关闭取决于上游会话链要求。', [
    'true',
    'false'
  ]),
  user
]
const claude: ParameterPreset[] = [
  {
    ...temperature,
    description: '常见范围 0–1，越低越稳定。部分模型或思考模式限制该参数；通常只调整 temperature 或 top_p 之一。',
    values: ['0', '0.2', '0.5', '0.7', '1']
  },
  topP,
  maxTokens,
  compatibleEffort,
  clearThinking,
  preset('thinking.type', '思考模式', '按上游支持的模式填写。固定预算使用 enabled，自适应使用 adaptive。', [
    'enabled',
    'adaptive',
    'disabled'
  ]),
  preset(
    'thinking.budget_tokens',
    '固定思考预算',
    'Claude 固定预算需至少 1024 且小于 max_tokens。请勿与自适应模式混用。',
    ['1024', '2048', '4096', '8192']
  ),
  preset('output_config.effort', '自适应思考强度', '适用于支持 Claude 自适应思考的接口。', [
    'low',
    'medium',
    'high',
    'max'
  ]),
  preset('top_k', '采样候选数量', '正整数，限制参与采样的候选 token 数；部分模型不支持。', ['1', '20', '40', '50']),
  preset('stop_sequences', '停止序列', '字符串数组；遇到任一序列时停止生成。需填写合法 JSON。', [
    '["END"]',
    '["STOP", "DONE"]'
  ]),
  preset(
    'tool_choice',
    '工具选择策略',
    'JSON 对象：auto 自动选择、any 要求使用工具、none 禁用工具；具体工具需填写 name。',
    ['{"type":"auto"}', '{"type":"any"}', '{"type":"none"}']
  ),
  preset('metadata.user_id', '匿名用户标识', '用于关联终端用户的字符串，避免填写个人信息。', [])
]
const gemini: ParameterPreset[] = [
  preset('generationConfig.temperature', '采样温度', '常见范围 0–2，越低越稳定，具体范围取决于模型。', [
    '0',
    '0.2',
    '0.7',
    '1',
    '1.5',
    '2'
  ]),
  preset('generationConfig.topP', '核采样概率', '取值 0–1，限制参与采样的累计概率。', ['0.1', '0.5', '0.9', '1']),
  preset('generationConfig.topK', '采样候选数量', '正整数，限制参与采样的候选 token 数；需模型支持。', [
    '1',
    '20',
    '40',
    '64'
  ]),
  preset('generationConfig.maxOutputTokens', '输出 token 上限', '正整数，上限及推理 token 的计入方式取决于模型。', [
    '1024',
    '4096',
    '8192',
    '16384'
  ]),
  preset('generationConfig.stopSequences', '停止序列', '字符串数组，遇到任一序列时停止生成。', [
    '["END"]',
    '["STOP", "DONE"]'
  ]),
  preset('generationConfig.seed', '采样种子', seed.description, ['0', '42', '1234']),
  preset('generationConfig.candidateCount', '候选数量', '正整数，多候选可能增加费用，需模型支持。', ['1', '2', '4']),
  preset('generationConfig.responseMimeType', '响应类型', '控制文本或 JSON 输出；需要模型支持。', [
    'text/plain',
    'application/json'
  ]),
  preset(
    'generationConfig.responseSchema',
    'JSON 响应结构',
    'JSON 对象，需与 application/json 响应类型配合，并填写实际 schema。',
    []
  ),
  preset('generationConfig.frequencyPenalty', '重复频率惩罚', '正数降低高频 token 重复，具体范围以模型文档为准。', [
    '0',
    '0.5',
    '1'
  ]),
  preset('generationConfig.presencePenalty', '话题重复惩罚', '正数鼓励引入新话题，具体范围以模型文档为准。', [
    '0',
    '0.5',
    '1'
  ])
]
export const imagesParamPresets: ParameterPreset[] = [
  preset('size', '图片尺寸', '输出图片尺寸，常用值为 1024x1024；支持的尺寸取决于图片模型。', [
    '1024x1024',
    '1792x1024',
    '1024x1792',
    '1536x1024',
    '1024x1536',
    '512x512',
    '256x256',
    'auto'
  ]),
  preset('quality', '图片质量', '生成质量预设：standard、hd 或 auto、low、medium、high，支持的枚举取决于图片模型。', [
    'standard',
    'hd',
    'auto',
    'low',
    'medium',
    'high'
  ]),
  preset('style', '画风', 'vivid 生动鲜明，natural 自然写实；需图片模型支持。', ['vivid', 'natural']),
  preset('n', '图片数量', '生成图片数量，常见范围 1–10，部分模型仅支持 1；数量增加通常会增加费用。', [
    '1',
    '2',
    '3',
    '4',
    '5',
    '6',
    '7',
    '8',
    '9',
    '10'
  ]),
  preset('background', '背景', '透明、实色或自动，需要图片模型支持。', ['auto', 'transparent', 'opaque']),
  preset('output_format', '上游图片格式', '控制上游输出编码，与渠道最终输出格式设置不同；需模型支持。', [
    'png',
    'jpeg',
    'webp'
  ]),
  preset('response_format', '响应格式', '返回图片 URL 或 Base64 数据，具体支持情况由模型决定。', ['url', 'b64_json']),
  preset('output_compression', '图片压缩质量', 'JPEG/WebP 常用 0–100 的整数，数值越高质量越好。', [
    '75',
    '85',
    '95',
    '100'
  ]),
  preset('watermark', '水印', '布尔值，仅部分供应商支持，关闭前请确认上游允许。', ['false', 'true']),
  seed,
  user
]
export function channelParamPresets(serviceType: string): readonly ParameterPreset[] {
  switch (serviceType) {
    case 'gemini':
      return gemini
    case 'claude':
      return claude
    case 'responses':
      return responses
    case 'openai':
    case 'chat':
      return chat
    default:
      return []
  }
}
