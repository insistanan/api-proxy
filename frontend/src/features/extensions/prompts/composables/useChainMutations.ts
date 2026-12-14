import type { Ref } from 'vue'
import { promptChainsApi } from '@/api/prompts'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import { useConfirm } from '@/shared/composables/useConfirm'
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
}

// 保存、删除等会改动服务端数据的操作集中在此，宿主只提供状态与写入通道。
export function useChainMutations(host: ChainMutationsHost) {
  const { askConfirm } = useConfirm()
  const { graph, name, error, saveAs, store, editor, write, markSaved, open, showToast } = host

  function save() {
    const template = saveAs.value ? saveAs.value.kind === 'template' : editor.current.value?.isTemplate
    const input = { ...graph.value, name: (saveAs.value?.name ?? name.value).trim() }
    const blank = input.nodes.findIndex(n => !n.content.trim())
    if (!input.name || !input.nodes.length || blank >= 0) {
      error.value = !input.name ? `请填写${template ? '模板' : '记录'}名称` : !input.nodes.length ? '请添加节点' : `请填写节点 ${blank + 1} 的内容`
      return
    }
    if (saveAs.value?.kind === 'template') {
      return write(() => promptChainsApi.create({ ...input, isTemplate: true }), saved => {
        store.upsert(saved)
        saveAs.value = null
        showToast('模板已保存', 'success')
      })
    }
    const original = saveAs.value ? undefined : editor.current.value
    return write(async () => {
      await editor.settle(false)
      const draft = editor.draftRef()
      return original ? promptChainsApi.update({ ...original, ...input }, draft) : promptChainsApi.create(input, draft)
    }, saved => {
      store.upsert(saved)
      editor.forget()
      editor.select(saved)
      name.value = saved.name
      saveAs.value = null
      markSaved()
      editor.remember()
      showToast(saved.isTemplate ? '模板已保存' : '记录已保存', 'success')
    })
  }

  function discard() {
    askConfirm({
      message: '放弃当前草稿及其未同步的修改？已保存的内容会保留。', confirmText: '放弃草稿',
      action: () => write(async () => {
        await editor.settle(false)
        const draft = editor.draftRef()
        if (draft) await promptChainsApi.discardDraft(draft)
      }, () => {
        editor.forget()
        open(editor.current.value?.id)
      })
    })
  }

  function remove() {
    const entry = editor.current.value
    if (!entry) return
    const kind = entry.isTemplate ? '模板' : '记录'
    askConfirm({
      message: `删除${kind}「${entry.name}」及其全部节点和连线？${editor.hasDraft.value ? '当前草稿也将删除。' : ''}此操作不可恢复。`,
      confirmText: `删除${kind}`,
      action: () => write(async () => {
        await editor.settle(false)
        return promptChainsApi.remove(entry, editor.draftRef())
      }, () => {
        editor.forget()
        store.remove(entry.id)
        open(store.records[0]?.id)
        showToast(`${kind}已删除`, 'success')
      })
    })
  }

  function removeTemplate(id: string) {
    const template = store.templates.find(item => item.id === id)
    if (!template || editor.current.value?.id === id) return
    askConfirm({
      message: `删除模板「${template.name}」？已创建的记录不受影响。`,
      confirmText: '删除模板',
      action: () => write(() => promptChainsApi.remove(template), () => {
        store.remove(id)
        showToast('模板已删除', 'success')
      })
    })
  }

  return { save, discard, remove, removeTemplate }
}
