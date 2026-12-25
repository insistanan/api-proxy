<template>
  <AddChannelModal
    v-model:channel-type="dialogStore.channelType"
    :show="dialogStore.showAddChannelModal"
    :channel="dialogStore.editingChannel"
    :copy-source="dialogStore.copyingChannel"
    :copy-source-type="dialogStore.copySourceType"
    :initial-pool-id="dialogStore.initialPoolId"
    :allow-protocol-change="dialogStore.allowProtocolChange"
    :draft-preset="dialogStore.draftPreset"
    :saving="channelStore.isSavingChannel || channelStore.isDeletingChannel"
    @update:show="
      visible => {
        if (!visible) dialogStore.closeAddChannelModal()
      }
    "
    @save="handleSaveChannel"
  />
</template>

<script setup lang="ts">
import { errorMessage } from '@/shared/utils/errors'
import { useRouter } from 'vue-router'
import type { ChannelPayload } from '@/types'
import AddChannelModal from '@/features/channels/components/form/AddChannelModal.vue'
import { useChannelActions } from '@/features/channels/composables/useChannelActions'
import { useChannelStore } from '@/features/channels/stores/channel'
import { useDialogStore } from '@/features/channels/stores/dialog'
import { useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'

const router = useRouter()
const auth = useAuthStore()
const channelStore = useChannelStore()
const dialogStore = useDialogStore()
const { showToast } = useToast()
const { saveChannel, refreshVisionChannelPool, handleAuthError } = useChannelActions(showToast)

async function handleSaveChannel(channel: ChannelPayload, options?: { isQuickAdd?: boolean }) {
  const copying = !!dialogStore.copyingChannel
  const generation = auth.generation
  const targetType = dialogStore.channelType
  await saveChannel(channel, options, handleAuthError)
  if (generation !== auth.generation || dialogStore.showAddChannelModal) return
  await refreshVisionChannelPool()
  if (generation !== auth.generation) return
  if (copying && !dialogStore.showAddChannelModal && targetType !== channelStore.activeTab) {
    try {
      const result = await router.push(`/channels/${targetType}`)
      if (result) showToast(`渠道已创建，未切换到 ${targetType} 入口`, 'warning')
    } catch (error) {
      showToast(`渠道已创建，但切换协议失败：${errorMessage(error, '未知错误')}`, 'warning')
    }
  }
}
</script>
