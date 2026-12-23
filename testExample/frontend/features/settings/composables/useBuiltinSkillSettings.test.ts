// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { builtinSkillSettingsApi as api } from '@/api/builtinSkillSettings'
import { settingsApi } from '@/api/settings'
import { useBuiltinSkillSettings } from '@/features/settings/composables/useBuiltinSkillSettings'
import { ApiError } from '@/shared/services/http'
import type { BuiltinSkillSettings } from '@/types/builtinSkillSettings'

function profile(revision = 'initial'): BuiltinSkillSettings {
  return {
    revision,
    local: false,
    url: 'https://gateway.example',
    key: '',
    hasKey: true,
    model: 'image',
    download_proxy: '',
    size: '',
    quality: '',
    format: '',
    count: 1,
    mode: 'standard',
    language: '',
    searchId: '',
    readId: '',
    channels: [],
    limit: 5,
    searches: 8,
    reads: 8,
    seconds: 180,
    saveSources: false,
    saveDir: ''
  }
}

beforeEach(() => {
  vi.spyOn(api, 'defaults').mockResolvedValue({
    url: 'http://localhost:3000',
    hasKey: true,
    models: ['local'],
    defaultImageModel: 'local',
    researchDir: ''
  })
  vi.spyOn(api, 'get').mockImplementation(async () => profile())
  vi.spyOn(settingsApi, 'getModelSuggestions').mockResolvedValue([])
})

afterEach(() => {
  vi.restoreAllMocks()
})

it('本机模型清单可以为空，缺少连接字段则不能替换当前草稿', async () => {
  const editor = useBuiltinSkillSettings('generate-image', ref(false), ref(false), vi.fn())
  vi.mocked(api.defaults).mockResolvedValueOnce({
    url: 'http://localhost:3000',
    hasKey: true,
    models: [],
    defaultImageModel: 'image',
    researchDir: ''
  })
  expect(await editor.load()).toBe(true)
  editor.changeConnection(true)
  expect(editor.models.value).toEqual([])
  editor.draft.value!.model = 'custom'
  vi.mocked(api.defaults).mockResolvedValueOnce({
    url: '',
    hasKey: true,
    models: [],
    defaultImageModel: 'image',
    researchDir: ''
  })
  expect(await editor.load(true)).toBe(false)
  expect(editor.notice.value?.type).toBe('error')
  expect(editor.draft.value?.model).toBe('custom')
  expect(editor.dirty.value).toBe(true)
})

it('保存图片偏好不覆盖同版本研究草稿，撤销研究编辑后不再提示未保存', async () => {
  const saving = ref(false)
  const reload = ref(false)
  const research = useBuiltinSkillSettings('web-research', saving, reload, vi.fn())
  const image = useBuiltinSkillSettings('generate-image', saving, reload, research.syncSharedConnection)
  await Promise.all([research.load(), image.load()])
  research.draft.value!.reads = 12
  image.draft.value!.model = 'custom'
  vi.spyOn(api, 'save').mockResolvedValue({ ...profile('next'), model: 'custom' })
  await image.save()
  expect(research.draft.value).toMatchObject({ revision: 'next', reads: 12 })
  expect(research.dirty.value).toBe(true)
  research.draft.value!.reads = 8
  expect(research.dirty.value).toBe(false)
  expect(image.dirty.value).toBe(false)
})

it('密钥轮换或外部版本变化时保留旧草稿，确认重读失败也不丢失修改', async () => {
  const editor = useBuiltinSkillSettings('web-research', ref(false), ref(false), vi.fn())
  await editor.load()
  editor.draft.value!.limit = 9
  editor.syncSharedConnection(profile('rotated'))
  editor.syncSharedConnection(profile('newer'), 'rotated')
  expect(editor.draft.value).toMatchObject({ revision: 'initial', limit: 9 })
  expect(editor.notice.value?.type).toBe('warning')
  vi.mocked(api.get).mockRejectedValueOnce(new Error('读取失败')).mockResolvedValueOnce(profile('newer'))
  expect(await editor.load(true)).toBe(false)
  expect(editor.draft.value!.limit).toBe(9)
  expect(editor.dirty.value).toBe(true)
  expect(await editor.load(true)).toBe(true)
  expect(editor.draft.value!.revision).toBe('newer')
  expect(editor.dirty.value).toBe(false)
})

it('同步新连接后，旧连接检查失败不能清空新模型或写入错误', async () => {
  const editor = useBuiltinSkillSettings('generate-image', ref(false), ref(false), vi.fn())
  await editor.load()
  const check = vi.spyOn(api, 'check').mockRejectedValueOnce(new Error('旧连接失败'))
  const pending = editor.check()
  editor.syncSharedConnection({ ...profile('new'), local: true, url: 'http://localhost:3000' })
  await pending
  expect(check.mock.calls[0][2]?.aborted).toBe(true)
  expect(editor.models.value).toEqual(['local'])
  expect(editor.notice.value).toBeNull()
  expect(editor.checking.value).toBe(false)
})

it('重读开始后其他技能先保存，以保存后的完整配置为准', async () => {
  const editor = useBuiltinSkillSettings('web-research', ref(false), ref(false), vi.fn())
  await editor.load()
  const pending = editor.load()
  editor.syncSharedConnection({ ...profile('saved'), channels: ['new'] }, 'initial')
  await pending
  expect(editor.draft.value).toMatchObject({ revision: 'saved', channels: ['new'] })
  expect(editor.dirty.value).toBe(false)
})

it('两个草稿都切换到本机时不能把编辑后的地址当作旧连接基线', async () => {
  const saving = ref(false)
  const reload = ref(false)
  const research = useBuiltinSkillSettings('web-research', saving, reload, vi.fn())
  const image = useBuiltinSkillSettings('generate-image', saving, reload, research.syncSharedConnection)
  await Promise.all([research.load(), image.load()])
  research.changeConnection(true)
  image.changeConnection(true)
  vi.spyOn(api, 'save').mockResolvedValue({ ...profile('new'), local: true, url: 'http://localhost:3000' })
  await image.save()
  expect(research.draft.value?.revision).toBe('initial')
  expect(research.notice.value?.type).toBe('warning')
})

it.each(['committed', 'incomplete', 'invalid', 'offline'])('保存结果为 %s 时必须重新读取，不重复提交', async result => {
  const reload = ref(false)
  const editor = useBuiltinSkillSettings('web-research', ref(false), reload, vi.fn())
  await editor.load()
  editor.draft.value!.limit = 10
  const save = vi.spyOn(api, 'save')
  if (result === 'committed')
    save.mockRejectedValueOnce(new ApiError('已有文件写入', 500, undefined, 'CLIENT_FILES_COMMITTED', true))
  else if (result === 'invalid')
    save.mockRejectedValueOnce(new ApiError('响应无效', 200, undefined, 'INVALID_RESPONSE'))
  else if (result === 'offline') save.mockRejectedValueOnce(new TypeError('网络不可用'))
  else save.mockResolvedValueOnce(profile(''))
  await editor.save()
  expect(reload.value).toBe(true)
  expect(editor.dirty.value).toBe(true)
  await editor.save()
  expect(save).toHaveBeenCalledTimes(1)
})
