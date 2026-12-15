<template>
  <section class="min-w-0 space-y-3" aria-label="提示词链">
    <p v-if="loading" role="status" class="py-8 text-center text-sm text-muted-foreground">正在加载提示词链…</p>
    <UiAlert v-else-if="loadError" type="error">
      {{ loadError }}
      <TooltipButton icon="mdi-refresh" text="重新加载" aria-label="重新加载" @click="load" />
    </UiAlert>
    <template v-else>
      <div
        role="group"
        :aria-label="`${kind}操作`"
        class="flex flex-wrap items-center gap-2 border-b border-border pb-3"
      >
        <UiSelect
          v-if="options.length"
          aria-label="选择记录或草稿"
          class="w-full sm:w-60"
          :model-value="selection"
          :items="options"
          :disabled="busy"
          placeholder="选择记录或草稿"
          @update:model-value="switchTo"
        />
        <UiInput
          v-model="name"
          :aria-label="`${kind}名称`"
          :placeholder="`${kind}名称`"
          maxlength="200"
          class="min-w-40 flex-1"
          :disabled="busy"
        />
        <div class="flex flex-wrap items-center gap-1">
          <UiButton variant="text" prepend-icon="mdi-plus" :disabled="busy" @click="switchTo()">新建记录</UiButton>
          <UiButton variant="text" prepend-icon="mdi-view-grid-outline" :disabled="busy" @click="openPicker"
            >套用模板</UiButton
          >
          <UiButton
            v-if="!current?.isTemplate"
            variant="text"
            :disabled="busy || !nodes.length"
            @click="startCopy('template')"
            >存为模板</UiButton
          >
          <TooltipButton
            v-if="current && !current.isTemplate"
            text="另存为新记录"
            aria-label="另存为新记录"
            icon="mdi-content-copy"
            :disabled="busy"
            @click="startCopy('record')"
          />
          <UiButton v-if="current && hasDraft" variant="text" :disabled="busy" @click="discard"
            >还原已保存版本</UiButton
          >
          <UiButton
            v-if="current || hasDraft"
            variant="text"
            color="error"
            prepend-icon="mdi-delete"
            :disabled="busy"
            @click="remove"
            >删除{{ kind }}</UiButton
          >
          <UiButton color="primary" prepend-icon="mdi-content-save" :disabled="busy || !dirty" @click="save"
            >保存{{ kind }}</UiButton
          >
        </div>
      </div>
      <UiAlert v-if="error && !saveAs && !pickingTemplate" type="error">{{ error }}</UiAlert>
      <UiAlert v-if="notice" type="warning">{{ notice }}</UiAlert>
      <UiAlert v-if="storageError" type="warning">{{ storageError }}</UiAlert>
      <UiAlert v-if="syncError && pending" type="error">
        {{ syncError }}
        <UiButton v-if="canRetry" size="small" variant="text" :disabled="busy || syncing" @click="sync"
          >重试同步</UiButton
        >
      </UiAlert>
      <div role="status" class="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
        <span v-if="current?.isTemplate" class="font-medium text-primary">正在编辑模板</span>
        <span>{{ nodes.length }} 个节点 · {{ edges.length }} 条连线</span>
        <span v-if="busy">正在提交…</span>
        <span v-else-if="syncing">正在保存草稿…</span>
        <span v-else-if="pending" class="text-primary">草稿待同步</span>
        <span v-else-if="hasDraft" class="text-primary">草稿已保存</span>
        <span v-else-if="current" class="text-primary">{{ kind }}已保存</span>
        <span class="ml-auto">选中卡片后拖动边缘或四角调整大小。连接时从实心点拖到空心点，或依次点击两点。</span>
      </div>
      <PromptChainCanvas
        v-if="active"
        :key="canvasKey"
        v-model:nodes="nodes"
        v-model:edges="edges"
        :busy="busy"
        @remove="removeNode"
      />
    </template>
    <AppDialog
      v-if="saveAs"
      :model-value="true"
      :title="asTemplate ? '存为模板' : '另存为新记录'"
      :busy="busy"
      :confirm="{ text: asTemplate ? '存为模板' : '另存为', loading: busy, disabled: !saveAs.name.trim() }"
      @update:model-value="closeCopy"
      @confirm="save"
    >
      <UiAlert v-if="error" type="error" class="mb-3">{{ error }}</UiAlert>
      <UiInput v-model="saveAs.name" :label="asTemplate ? '模板名称' : '新记录名称'" maxlength="200" :disabled="busy" />
    </AppDialog>
    <AppDialog v-model="pickingTemplate" title="套用模板" :busy="busy">
      <UiAlert v-if="error || (pending && syncError)" type="error" class="mb-3">{{ error || syncError }}</UiAlert>
      <p v-if="!store.templates.length" class="text-sm text-muted-foreground">暂无可用模板</p>
      <ul v-else class="divide-y divide-border">
        <li v-for="item in store.templates" :key="item.id" class="flex flex-wrap items-center gap-2 py-3">
          <div class="min-w-0 flex-[1_1_10rem]">
            <p class="break-all text-sm font-medium">{{ item.name }}</p>
            <p class="mt-1 text-xs text-muted-foreground">
              {{ item.nodes.length }} 个节点 · {{ item.edges.length }} 条连线 ·
              {{ formatShortDateTime(item.updatedAt) }}
            </p>
          </div>
          <UiButton size="small" variant="outlined" :disabled="busy" @click="applyTemplate(item.id)">新建记录</UiButton>
          <UiButton
            size="small"
            variant="text"
            prepend-icon="mdi-pencil"
            :disabled="busy"
            @click="editTemplate(item.id)"
            >编辑模板</UiButton
          >
          <TooltipButton
            v-if="current?.id !== item.id"
            icon="mdi-delete"
            color="error"
            text="删除模板"
            :aria-label="`删除模板 ${item.name}`"
            :disabled="busy"
            @click="removeTemplate(item.id)"
          />
        </li>
      </ul>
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
  store,
  loading,
  busy,
  error,
  loadError,
  current,
  name,
  nodes,
  edges,
  dirty,
  dialog,
  canvasKey,
  drafts,
  selection,
  hasDraft,
  pending,
  syncing,
  syncError,
  storageError,
  notice,
  canRetry,
  sync,
  saveAs,
  pickingTemplate,
  applyTemplate,
  editTemplate,
  removeTemplate,
  load,
  switchTo,
  save,
  remove,
  removeNode,
  discard
} = usePromptChains()
const kind = computed(() => (current.value?.isTemplate ? '模板' : '记录'))
const asTemplate = computed(() => saveAs.value?.kind === 'template')
const options = computed(() => [
  ...drafts.value.map(item => ({
    title: `${store.templates.some(t => t.id === item.chainId) ? '模板草稿' : '草稿'} · ${item.graph.name.trim() || '未命名'} · ${item.updatedAt ? formatShortDateTime(item.updatedAt) : '待同步'}`,
    value: `draft:${item.id}`
  })),
  ...(current.value?.isTemplate ? [{ title: `模板 · ${current.value.name}`, value: current.value.id }] : []),
  ...store.records.map(entry => ({ title: entry.name, value: entry.id }))
])

function openPicker() {
  error.value = ''
  pickingTemplate.value = true
}

function startCopy(kind: 'record' | 'template') {
  error.value = ''
  saveAs.value = { kind, name: kind === 'template' ? name.value : `${name.value.slice(0, 195)} 副本` }
}

function closeCopy(open: boolean) {
  if (open || busy.value) return
  saveAs.value = null
  error.value = ''
}
</script>
