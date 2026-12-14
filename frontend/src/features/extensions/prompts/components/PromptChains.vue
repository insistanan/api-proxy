<template>
  <section class="min-w-0 space-y-3" aria-label="提示词链">
    <p v-if="loading" role="status" class="py-8 text-center text-sm text-muted-foreground">正在加载模板…</p>
    <UiAlert v-else-if="loadError" type="error">
      {{ loadError }}
      <TooltipButton icon="mdi-refresh" text="重新加载" aria-label="重新加载" @click="load" />
    </UiAlert>
    <template v-else>
      <div role="group" aria-label="模板操作" class="flex flex-wrap items-center gap-2 border-b border-border pb-3">
        <UiSelect
          v-if="options.length" aria-label="选择模板或草稿" class="w-full sm:w-60"
          :model-value="selection" :items="options" :disabled="busy" placeholder="选择模板或草稿"
          @update:model-value="switchTo"
        />
        <UiInput v-model="name" aria-label="模板名称" placeholder="模板名称" maxlength="200" class="min-w-40 flex-1" :disabled="busy" />
        <div class="flex flex-wrap items-center gap-1">
          <UiButton variant="text" prepend-icon="mdi-plus" :disabled="busy" @click="switchTo()">新建</UiButton>
          <TooltipButton v-if="current" text="删除模板" aria-label="删除模板" color="error" icon="mdi-delete" :disabled="busy" @click="remove" />
          <UiButton v-if="current" variant="outlined" prepend-icon="mdi-content-copy" :disabled="busy" @click="startCopy">另存为</UiButton>
          <UiButton v-if="hasDraft" variant="text" :disabled="busy" @click="discard">放弃草稿</UiButton>
          <UiButton color="primary" prepend-icon="mdi-content-save" :disabled="busy || !dirty" @click="save">保存模板</UiButton>
        </div>
      </div>
      <UiAlert v-if="error && copyName === null" type="error">{{ error }}</UiAlert>
      <UiAlert v-if="notice" type="warning">{{ notice }}</UiAlert>
      <UiAlert v-if="storageError" type="warning">{{ storageError }}</UiAlert>
      <UiAlert v-if="syncError && pending" type="error">
        {{ syncError }}
        <UiButton v-if="canRetry" size="small" variant="text" :disabled="busy || syncing" @click="sync">重试同步</UiButton>
      </UiAlert>
      <div role="status" class="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
        <span>{{ nodes.length }} 个节点 · {{ edges.length }} 条连线</span>
        <span v-if="busy">正在提交…</span>
        <span v-else-if="syncing">正在保存草稿…</span>
        <span v-else-if="pending" class="text-primary">草稿待同步</span>
        <span v-else-if="hasDraft" class="text-primary">草稿已保存</span>
        <span class="ml-auto">从右侧实心点拖到左侧空心点，或依次点击两点。每个端口可连多条线。</span>
      </div>
      <PromptChainCanvas v-if="active" :key="canvasKey" v-model:nodes="nodes" v-model:edges="edges" :busy="busy" @remove="removeNode" />
    </template>
    <AppDialog
      v-if="copyName !== null" :model-value="true" title="另存为新模板" :busy="busy"
      :confirm="{ text: '另存为', loading: busy, disabled: !copyName.trim() }"
      @update:model-value="closeCopy" @confirm="save"
    >
      <UiAlert v-if="error" type="error" class="mb-3">{{ error }}</UiAlert>
      <p class="mb-3 text-sm text-muted-foreground">将当前内容保存到新模板，原模板保持不变。</p>
      <UiInput v-model="copyName" label="新模板名称" maxlength="200" :disabled="busy" />
    </AppDialog>
    <DraftGuard :dirty="pending || syncing" :busy="busy" />
    <ConfirmDialog v-bind="dialog" />
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { formatShortDateTime } from '@/shared/utils/datetime'
import PromptChainCanvas from '@/features/extensions/prompts/components/PromptChainCanvas.vue'
import { usePromptChains } from '@/features/extensions/prompts/composables/usePromptChains'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'

defineProps<{ active: boolean }>()
const {
  store, loading, busy, error, loadError, current, name, nodes, edges, dirty, dialog, canvasKey,
  drafts, selection, hasDraft, pending, syncing, syncError, storageError, notice, canRetry, sync,
  copyName, load, switchTo, save, remove, removeNode, discard
} = usePromptChains()
const options = computed(() => [
  ...drafts.value.map(item => ({
    title: `草稿 · ${item.graph.name.trim() || '未命名'} · ${item.updatedAt ? formatShortDateTime(item.updatedAt) : '待同步'}`,
    value: `draft:${item.id}`
  })),
  ...store.entries.map(entry => ({ title: entry.name, value: entry.id }))
])

function startCopy() {
  error.value = ''
  copyName.value = `${name.value.slice(0, 195)} 副本`
}

function closeCopy(open: boolean) {
  if (open || busy.value) return
  copyName.value = null
  error.value = ''
}
</script>
