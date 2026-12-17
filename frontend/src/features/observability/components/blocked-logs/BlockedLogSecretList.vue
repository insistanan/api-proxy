<template>
  <p v-if="truncated" role="status" class="text-sm mb-2">命中原文超过 16 项，仅关联了前 16 个不同的值。</p>
  <ul class="secret-list">
    <li v-for="item in items" :key="item.placeholder" class="secret-item">
      <template v-if="item.found && item.original">
        <code class="secret-item__code">{{ item.original }}</code>
        <div class="secret-item__actions">
          <UiButton size="x-small" variant="text" prepend-icon="mdi-content-copy" @click="copyOriginal(item.original)">
            复制
          </UiButton>
          <UiButton
            v-if="canAllowlist(item.original)"
            size="x-small"
            variant="tonal"
            color="primary"
            :prepend-icon="savedRefs.has(item.placeholder) ? 'mdi-check' : 'mdi-shield-check'"
            :loading="addingKey === item.placeholder"
            :disabled="savedRefs.has(item.placeholder) || !!addingKey"
            @click="addToAllowlist(item)"
          >
            {{ savedRefs.get(item.placeholder) ?? '加入放行' }}
          </UiButton>
          <span v-else-if="Array.from(item.original).length > 256" class="text-xs text-muted-foreground"
            >超过 256 字符，无法加入放行列表</span
          >
        </div>
      </template>
      <span v-else class="text-sm text-muted-foreground">记录已过期或不存在</span>
    </li>
  </ul>
  <ConfirmDialog
    v-model="enableConfirmOpen"
    title="同时启用放行列表？"
    :message="enableConfirmMessage"
    confirm-text="加入并启用"
    :loading="addingKey !== ''"
    confirm-color="primary"
    @confirm="confirmAdd('enable')"
  >
    <template #secondary>
      <UiButton variant="text" :disabled="!!addingKey" @click="confirmAdd('saveOnly')">只保存</UiButton>
    </template>
  </ConfirmDialog>
</template>

<script setup lang="ts">
import { onUnmounted, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import type { BlockedLogSecret } from '@/types'
import { observabilityApi } from '@/api/observability'
import { settingsApi } from '@/api/settings'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'

const props = defineProps<{ items: BlockedLogSecret[]; truncated?: boolean }>()

const auth = useAuthStore()
const { copyText } = useClipboard()
const { showToast } = useToast()

const addingKey = ref('')
type SaveStatus = '已放行' | '已保存' | '已提交，待核对'
const savedRefs = ref(new Map<string, SaveStatus>())
let listGeneration = 0

// 两种选择都绑定弹窗打开时的配置，避免另一页修改规则后意外放行。
const enableConfirmOpen = ref(false)
const pendingAllowlist = ref<{ placeholder: string; revision: string } | null>(null)
const enableConfirmMessage = ref('')

const resetListState = () => {
  listGeneration++
  addingKey.value = ''
  savedRefs.value.clear()
  enableConfirmOpen.value = false
  pendingAllowlist.value = null
}

watch([() => props.items, () => auth.generation], resetListState, { flush: 'sync' })
onUnmounted(() => {
  listGeneration++
})

const canAllowlist = (value: string) => value.trim().length > 0 && Array.from(value).length <= 256
const markAllowlisted = (original: string, targetPlaceholder: string, status: SaveStatus) => {
  savedRefs.value.set(targetPlaceholder, status)
  for (const entry of props.items) {
    if (entry.found && entry.original === original) savedRefs.value.set(entry.placeholder, status)
  }
}

const copyOriginal = (value: string) => {
  void copyText(value, '已复制原文')
}

type AllowlistResult = Awaited<ReturnType<typeof observabilityApi.addBlockedLogAllowlist>>

type AddChoice = 'add' | 'enable' | 'saveOnly'

const submitAllowlist = async (
  original: string,
  targetPlaceholder: string,
  choice: AddChoice,
  revision?: string
): Promise<void> => {
  const generation = listGeneration
  const authGeneration = auth.generation
  addingKey.value = targetPlaceholder
  try {
    const result: AllowlistResult = await observabilityApi.addBlockedLogAllowlist({
      entry: original,
      mode: 'exact',
      confirmEnable: choice === 'enable',
      saveOnly: choice === 'saveOnly',
      expectedContentSafetyRevision: revision
    })
    if (generation !== listGeneration || authGeneration !== auth.generation) return
    markAllowlisted(
      original,
      targetPlaceholder,
      result.allowlistEnabled && !result.contentSafetyDisabled ? '已放行' : '已保存'
    )
    showToast(describeResult(result), result.contentSafetyDisabled ? 'warning' : 'success')
  } catch (error) {
    if (generation !== listGeneration || authGeneration !== auth.generation) return
    if (error instanceof ApiError && error.code === 'ALLOWLIST_ENABLE_CONFIRM') {
      const details = error.details as { reenabledEntryCount?: unknown; contentSafetyRevision?: unknown } | undefined
      const count = Number(details?.reenabledEntryCount)
      const currentRevision = details?.contentSafetyRevision
      if (!Number.isSafeInteger(count) || count < 0 || typeof currentRevision !== 'string' || !currentRevision) {
        showToast('无法确认放行列表的当前状态，请刷新内容安全设置后再试', 'error')
        return
      }
      pendingAllowlist.value = { placeholder: targetPlaceholder, revision: currentRevision }
      enableConfirmMessage.value = count
        ? `放行列表当前关闭。启用后，已有的 ${count} 条规则也会随内容安全一起生效。选择「只保存」可保持列表关闭。`
        : '放行列表当前关闭。选择「只保存」可添加这条规则并保持列表关闭。'
      enableConfirmOpen.value = true
      return
    }
    if (error instanceof ApiError && error.committed) {
      markAllowlisted(original, targetPlaceholder, '已提交，待核对')
      try {
        const { contentSafety } = await settingsApi.getSettings()
        if (generation !== listGeneration || authGeneration !== auth.generation) return
        if (contentSafety?.allowlist?.entries?.includes(original)) {
          const active = contentSafety.enabled && contentSafety.allowlist.enabled
          markAllowlisted(original, targetPlaceholder, active ? '已放行' : '已保存')
          showToast(`${error.message}；已核对当前设置，规则${active ? '已生效' : '尚未启用'}`, 'warning')
        } else {
          showToast(`${error.message}；当前列表中未找到该值，请核对内容安全设置`, 'warning')
        }
      } catch (readError) {
        if (generation !== listGeneration || authGeneration !== auth.generation) return
        showToast(`${error.message}；重新读取放行列表失败：${apiErrorText(readError)}，请核对设置后再操作`, 'warning')
      }
      return
    }
    showToast(`加入放行列表失败：${apiErrorText(error)}`, 'error')
  } finally {
    if (generation === listGeneration && addingKey.value === targetPlaceholder) {
      addingKey.value = ''
    }
  }
}

const describeResult = (result: AllowlistResult): string => {
  const parts: string[] = []
  if (!result.allowlistEnabled) {
    parts.push(result.added ? '已保存，放行列表仍处于关闭状态' : '该值已在列表中，放行列表仍处于关闭状态')
  } else if (result.reenabledAllowlist && result.reenabledEntryCount > 0) {
    parts.push(`已启用放行列表，包含 ${result.reenabledEntryCount} 条已有规则`)
  } else if (result.added) {
    parts.push('已加入放行列表')
  } else if (result.alreadyExists) {
    parts.push('该值已在放行列表中')
  } else {
    parts.push('放行列表已更新')
  }
  if (result.contentSafetyDisabled) {
    parts.push('内容安全总开关当前关闭，放行规则暂未生效')
  }
  return parts.join('；')
}

const addToAllowlist = async (item: BlockedLogSecret) => {
  const original = item.original
  if (!original || !canAllowlist(original) || savedRefs.value.has(item.placeholder) || addingKey.value) return
  await submitAllowlist(original, item.placeholder, 'add')
}

const confirmAdd = async (choice: 'enable' | 'saveOnly') => {
  const confirmation = pendingAllowlist.value
  if (!confirmation) return
  const pending = props.items.find(item => item.placeholder === confirmation.placeholder)
  if (!pending?.original || addingKey.value) return
  enableConfirmOpen.value = false
  pendingAllowlist.value = null
  await submitAllowlist(pending.original, pending.placeholder, choice, confirmation.revision)
}
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
