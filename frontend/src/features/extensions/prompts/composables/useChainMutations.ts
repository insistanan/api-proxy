import type { Ref } from 'vue'
import { promptChainsApi } from '@/api/prompts'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import type { ConfirmRequest } from '@/shared/composables/useConfirm'
import type { ToastType } from '@/shared/composables/useToast'
import type { PromptChainInput } from '@/types/prompt-library'
import type { useChainDrafts } from './useChainDrafts'

type Store = ReturnType<typeof usePromptChainsStore>
type Drafts = ReturnType<typeof useChainDrafts>
type Write = <T>(action: () => Promise<T>, apply: (result: T) => void) => void

export interface ChainMutationsHost {
  graph: Ref<PromptChainInput>
  name: Ref<string>
  error: Ref<string>
  saveAs: Ref<{ kind: 'record' | 'template'; name: string } | null>
  store: Store
  editor: Drafts
  write: Write
  markSaved: () => void
  open: (key?: string, initial?: PromptChainInput) => void
  showToast: (message: string, type?: ToastType) => void
  askConfirm: (request: ConfirmRequest) => void
}

// 保存、删除等会改动服务端数据的操作集中在此，宿主只提供状态与写入通道。
export function useChainMutations(host: ChainMutationsHost) {
  const { graph, name, error, saveAs, store, editor, write, markSaved, open, showToast, askConfirm } = host

  function save() {
    const template = saveAs.value ? saveAs.value.kind === 'template' : editor.current.value?.isTemplate
    const input = { ...graph.value, name: (saveAs.value?.name ?? name.value).trim() }
    const blank = input.nodes.findIndex(n => !n.content.trim())
    if (!input.name || !input.nodes.length || blank >= 0) {
      error.value = !input.name
        ? `请填写${template ? '模板' : '记录'}名称`
        : !input.nodes.length
          ? '请添加节点'
          : `请填写节点 ${blank + 1} 的内容`
      return
    }
    if (saveAs.value?.kind === 'template') {
      return write(
        () => promptChainsApi.create({ ...input, isTemplate: true }),
        saved => {
          store.upsert(saved)
          saveAs.value = null
          showToast('模板已保存', 'success')
        }
      )
    }
    const original = saveAs.value ? undefined : editor.current.value
    return write(
      async () => {
        await editor.settle(false)
        const draft = editor.draftRef()
        return original
          ? promptChainsApi.update({ ...original, ...input }, draft)
          : promptChainsApi.create(input, draft)
      },
      saved => {
        store.upsert(saved)
        editor.forget()
        editor.select(saved)
        name.value = saved.name
        saveAs.value = null
        markSaved()
        editor.remember()
        showToast(saved.isTemplate ? '模板已保存' : '记录已保存', 'success')
      }
    )
  }

  function discard() {
    const entry = editor.current.value
    if (!entry || !editor.hasDraft.value) return
    askConfirm({
      message: `将「${entry.name}」还原到上次保存的版本？当前草稿及未同步的修改将被删除。`,
      confirmText: '还原已保存版本',
      action: () =>
        write(
          async () => {
            await editor.settle(false)
            const draft = editor.draftRef()
            if (draft) await promptChainsApi.discardDraft(draft)
          },
          () => {
            editor.forget()
            open(entry.id)
            showToast('已还原到上次保存的版本', 'success')
          }
        )
    })
  }

  function remove() {
    const entry = editor.current.value
    if (!entry && !editor.hasDraft.value) return
    const kind = entry?.isTemplate ? '模板' : '记录'
    const title = entry?.name ?? (name.value.trim() || '未命名')
    askConfirm({
      message: `删除${kind}「${title}」及其全部节点和连线？${entry && editor.hasDraft.value ? '当前草稿也将删除。' : ''}此操作不可恢复。`,
      confirmText: `删除${kind}`,
      action: () =>
        write(
          async () => {
            await editor.settle(false)
            const draft = editor.draftRef()
            if (entry) await promptChainsApi.remove(entry, draft)
            else if (draft) await promptChainsApi.discardDraft(draft)
          },
          () => {
            editor.forget()
            if (entry) store.remove(entry.id)
            open(store.records[0]?.id)
            showToast(`${kind}已删除`, 'success')
          }
        )
    })
  }

  function removeTemplate(id: string) {
    const template = store.templates.find(item => item.id === id)
    if (!template || editor.current.value?.id === id) return
    askConfirm({
      message: `删除模板「${template.name}」？已创建的记录不受影响。`,
      confirmText: '删除模板',
      action: () =>
        write(
          () => promptChainsApi.remove(template),
          () => {
            store.remove(id)
            showToast('模板已删除', 'success')
          }
        )
    })
  }

  return { save, discard, remove, removeTemplate }
}
