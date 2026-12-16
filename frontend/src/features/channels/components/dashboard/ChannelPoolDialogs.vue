<template>
  <AppDialog
    v-model="poolDialog"
    :busy="saving"
    :title="editingPool ? '编辑分组' : '新建分组'"
    size="sm"
    :cancel-action="requestClosePool"
    :confirm="{ text: '保存', loading: saving, disabled: !poolName.trim() || !normalizedPoolMatcher }"
    @confirm="savePool"
  >
    <UiInput v-model="poolName" label="名称" density="compact" autofocus />
    <UiSelect
      v-model="poolMatcher"
      searchable
      creatable
      label="模型名称包含"
      :items="matcherOptions"
      @keyup.enter="savePool"
    />
  </AppDialog>

  <DraftGuard :dirty="poolDialog && poolDirty" :busy="saving" />
  <ConfirmDialog v-bind="discardDialog" />
  <ConfirmDialog
    v-model="deletePoolDialog"
    title="删除分组"
    :message="deletePoolMessage"
    confirm-text="删除"
    :loading="saving"
    @confirm="deletePool"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { ApiError } from '@/shared/services/http'
import type { ApiTab, ChannelPool, ChannelDeletionImpact } from '@/types'
import { channelsApi } from '@/features/channels/services/channels'
import { deletionImpactWarning } from '@/features/channels/utils/deletionImpact'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import { useConfirm } from '@/shared/composables/useConfirm'

const props = defineProps<{ channelType: ApiTab; loadPools: () => Promise<void> }>()
const emit = defineEmits<{ success: [message: string]; error: [message: string]; refresh: [] }>()

const saving = ref(false)
const poolDialog = ref(false)
const deletePoolDialog = ref(false)
const editingPool = ref<ChannelPool | null>(null)
const deletingPool = ref<ChannelPool | null>(null)
const deletingPoolKind = ref<ApiTab>(props.channelType)
const deletingPoolImpact = ref<ChannelDeletionImpact | null>(null)
const preparingDelete = ref(false)
const poolName = ref('')
const poolMatcher = ref<string | null>('')
const { askConfirm, dialog: discardDialog } = useConfirm()
const poolDirty = computed(
  () =>
    poolName.value !== (editingPool.value?.name ?? '') ||
    (poolMatcher.value ?? '') !== (editingPool.value?.modelMatcher ?? '')
)

function requestClosePool() {
  if (!poolDirty.value) {
    poolDialog.value = false
    return
  }
  askConfirm({
    message: '分组修改尚未保存，放弃修改并关闭吗？',
    confirmText: '放弃修改',
    action: () => {
      poolDialog.value = false
    }
  })
}

const errorMessage = (error: unknown) => (error instanceof Error ? error.message : String(error))
const normalizedPoolMatcher = computed(() => String(poolMatcher.value ?? '').trim())
const deletePoolMessage = computed(() => {
  const impact = deletingPoolImpact.value
  if (!impact) return ''
  return `确定删除分组“${impact.name}”吗？该分组下的全部 ${impact.channelCount} 个渠道也将一并删除（含暂停、备用、弃用及图片理解渠道），此操作不可撤销。${deletionImpactWarning(impact)}`
})

const matcherOptions = computed(() => {
  if (props.channelType === 'messages') return ['claude']
  if (props.channelType === 'responses') return ['gpt']
  if (props.channelType === 'gemini') return ['gemini']
  return []
})

const openCreateDialog = () => {
  editingPool.value = null
  poolName.value = ''
  poolMatcher.value = ''
  poolDialog.value = true
}

const openEditDialog = (pool: ChannelPool) => {
  if (pool.id === 'default') return
  editingPool.value = pool
  poolName.value = pool.name
  poolMatcher.value = pool.modelMatcher
  poolDialog.value = true
}

const savePool = async () => {
  if (saving.value) return
  const name = poolName.value.trim()
  const modelMatcher = normalizedPoolMatcher.value
  if (!name || !modelMatcher) return
  return runWithBusy(
    saving,
    async () => {
      if (editingPool.value) {
        await channelsApi.updateChannelPool(props.channelType, editingPool.value.id, { name, modelMatcher })
        emit('success', '分组配置已更新')
      } else {
        await channelsApi.createChannelPool(props.channelType, { name, modelMatcher })
        emit('success', '分组已创建')
      }
      poolDialog.value = false
      await props.loadPools()
    },
    async error => {
      if (error instanceof ApiError && error.committed) {
        poolDialog.value = false
        emit('error', `${errorMessage(error)}（分组已写入，请刷新核对，请勿重复创建）`)
        await props.loadPools()
        return
      }
      emit('error', `保存分组失败：${errorMessage(error)}`)
    }
  )
}

const openDeletePoolDialog = async (pool: ChannelPool) => {
  if (preparingDelete.value || saving.value || deletePoolDialog.value) return
  const kind = props.channelType
  return runWithBusy(
    preparingDelete,
    async () => {
      const impact = await channelsApi.getChannelPoolDeletionImpact(kind, pool.id)
      if (kind !== props.channelType) return
      deletingPool.value = pool
      deletingPoolKind.value = kind
      deletingPoolImpact.value = impact
      deletePoolDialog.value = true
    },
    error => {
      emit('error', `读取分组删除影响失败：${errorMessage(error)}`)
    }
  )
}

const deletePool = async () => {
  const pool = deletingPool.value
  if (!pool || saving.value) return
  return runWithBusy(
    saving,
    async () => {
      await channelsApi.deleteChannelPool(deletingPoolKind.value, pool.id)
      deletePoolDialog.value = false
      emit('success', '分组及其渠道已删除')
      emit('refresh')
      await props.loadPools()
    },
    async error => {
      if (error instanceof ApiError && error.committed) {
        deletePoolDialog.value = false
        emit('refresh')
        await props.loadPools()
        emit('error', `${errorMessage(error)}（分组及渠道删除已写入，请刷新核对，请勿重复提交）`)
        return
      }
      emit('error', `删除分组失败：${errorMessage(error)}`)
    }
  )
}

watch(
  () => props.channelType,
  () => {
    deletePoolDialog.value = false
  }
)
defineExpose({ openCreateDialog, openEditDialog, openDeletePoolDialog })
</script>
