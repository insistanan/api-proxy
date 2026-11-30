import type { Dataset, DatasetSample } from '@/types'

type Fields = Record<string, unknown>

const isObject = (value: unknown): value is Fields => value !== null && typeof value === 'object'

function requireTextFields<K extends string>(
  fields: Fields, keys: K[], owner: '数据集' | '样本'
): asserts fields is Fields & Record<K, string> {
  for (const key of keys) {
    const value = fields[key]
    if (typeof value !== 'string' || (owner === '样本' && !value.trim())) {
      throw new Error(`${owner}缺少有效的 ${key} 字段`)
    }
  }
}

function parseSample(row: unknown): DatasetSample {
  if (!isObject(row)) throw new Error('样本格式无效')
  requireTextFields(row, ['id', 'label', 'text', 'family', 'source'], '样本')
  const { id, label, text, family, source, negative, approved, split } = row
  if (typeof negative !== 'boolean' || typeof approved !== 'boolean') throw new Error('样本正反例和批准标记必须是布尔值')
  if (split !== 'index' && split !== 'eval') throw new Error('样本用途必须是 index 或 eval')

  const optionalText = (key: string) => {
    const value = row[key]
    if (value === undefined || typeof value === 'string') return value
    throw new Error(`样本 ${key} 字段无效`)
  }
  // 外部文件不能批准样本；只复制支持的字段，导入后重新审核。
  return {
    id, label, text, family, source, negative, split, approved: false,
    tool: optionalText('tool'), platform: optionalText('platform'), pattern: optionalText('pattern')
  }
}

export function parseDatasetImport(text: string): Dataset {
  const data: unknown = JSON.parse(text)
  if (!isObject(data)) throw new Error('文件不是有效的数据集对象')
  requireTextFields(data, ['id', 'name', 'description'], '数据集')
  const { id, name, description, kind, samples } = data
  if (kind !== 'intent' && kind !== 'safety') throw new Error('数据集用途必须是 intent 或 safety')
  if (!Array.isArray(samples) || samples.length > 5000) throw new Error('样本必须是数组，且不超过 5000 条')
  return { id, name, description, kind, revision: 0, samples: samples.map(parseSample) }
}
