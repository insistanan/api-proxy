import { apiRequest } from '@/shared/services/http'
import type { ModelTestRecord } from '@/types/model-test'

export class TestRecordSaveError extends Error {}

export async function saveModelTest(record: Omit<ModelTestRecord, 'testedAt'>) {
  try {
    return await apiRequest<ModelTestRecord>('/model-tests', { method: 'POST', body: JSON.stringify(record), signal: AbortSignal.timeout(10_000) })
  } catch (error) {
    throw new TestRecordSaveError(`测试记录保存失败：${error instanceof Error ? error.message : String(error)}`)
  }
}
