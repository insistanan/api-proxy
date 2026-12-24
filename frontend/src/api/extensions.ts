// 扩展导入导出 API：复用统一 HTTP 基础层。
import { apiDownload, apiRequest } from '@/shared/services/http'

export interface ExtensionSelection {
  skills: string[]
  mcp: string[]
}

export interface ExtensionImportPlan {
  revision: string
  entries: { id: string; conflict: boolean; status?: string; targets?: string[] }[]
}

export const extensionsApi = {
  inventory: () => apiRequest<ExtensionSelection>('/extensions/inventory'),
  exportArchive: (selection: ExtensionSelection) => apiDownload('/extensions/export', selection),
  previewImport: (file: File) =>
    apiRequest<ExtensionImportPlan>('/extensions/import', {
      method: 'POST',
      body: file,
      headers: { 'Content-Type': 'application/octet-stream' }
    }),
  applyImport: (file: File, revision: string, applyIds: string[]) => {
    const params = new URLSearchParams({ revision })
    applyIds.forEach(id => params.append('apply', id))
    return apiRequest<ExtensionImportPlan>(`/extensions/import?${params}`, {
      method: 'POST',
      body: file,
      headers: { 'Content-Type': 'application/octet-stream' }
    })
  }
}
