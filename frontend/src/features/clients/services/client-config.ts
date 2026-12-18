import { clientConfigApi } from '@/api/clients'
import { filterProxyModelsByKind } from '@/features/clients/utils/proxyModelImport'
import type { ApiTab } from '@/types'

export async function fetchProxyModelIds(kind: ApiTab): Promise<string[]> {
  const { data } = await clientConfigApi.getProxyModels(kind)
  const ids = filterProxyModelsByKind(data, kind)
  if (!ids.length) throw new Error(`本代理 ${kind} 协议分组下暂无模型，请先在渠道管理中配置分组`)
  return ids
}
