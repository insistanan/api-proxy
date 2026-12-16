<template>
  <ul class="secret-list">
    <li v-for="item in items" :key="item.placeholder" class="secret-item">
      <template v-if="item.found && item.original">
        <code class="secret-item__code">{{ item.original }}</code>
        <div class="secret-item__actions">
          <UiButton
            size="x-small"
            variant="text"
            prepend-icon="mdi-content-copy"
            @click="copyOriginal(item.original)"
          >
            复制
          </UiButton>
          <UiButton
            v-if="canAllowlist(item.original)"
            size="x-small"
            variant="tonal"
            :color="isAllowlisted(item.original) ? 'success' : 'primary'"
            :prepend-icon="isAllowlisted(item.original) ? 'mdi-check' : 'mdi-shield-check-outline'"
            :loading="addingKey === item.placeholder"
            :disabled="isAllowlisted(item.original) || (addingKey !== '' && addingKey !== item.placeholder)"
            @click="addToAllowlist(item)"
          >
            {{ isAllowlisted(item.original) ? '已放行' : '加入放行' }}
          </UiButton>
          <span v-else-if="Array.from(item.original).length > 256" class="text-xs text-muted-foreground"
            >超过 256 字符，请手动配置</span
          >
        </div>
      </template>
      <span v-else class="text-sm text-muted-foreground">记录已过期或不存在</span>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import type { BlockedLogSecret } from '@/types'
import { observabilityApi } from '@/api/observability'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useToast } from '@/shared/composables/useToast'

const props = defineProps<{ items: BlockedLogSecret[] }>()

const { copyText } = useClipboard()
const { showToast } = useToast()

const addingKey = ref('')
const allowlisted = ref<Record<string, boolean>>({})

watch(
  () => props.items,
  () => {
    addingKey.value = ''
    allowlisted.value = {}
  }
)

const canAllowlist = (value: string) => value.trim().length > 0 && Array.from(value).length <= 256
const isAllowlisted = (value: string) => Boolean(allowlisted.value[value])

const copyOriginal = (value: string) => {
  void copyText(value, '已复制原文')
}

const addToAllowlist = async (item: BlockedLogSecret) => {
  const original = item.original
  if (!original || !canAllowlist(original) || isAllowlisted(original) || addingKey.value) return
  addingKey.value = item.placeholder
  try {
    const result = await observabilityApi.addBlockedLogAllowlist(original)
    allowlisted.value = { ...allowlisted.value, [original]: true }
    showToast(result.added ? '已加入放行列表，新请求将跳过该值' : '该值已在放行列表中', 'success')
  } catch (error) {
    if (error instanceof ApiError && error.committed) {
      allowlisted.value = { ...allowlisted.value, [original]: true }
      showToast(apiErrorText(error), 'warning')
    } else {
      showToast(`加入放行列表失败：${apiErrorText(error)}`, 'error')
    }
  } finally {
    addingKey.value = ''
  }
}
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
