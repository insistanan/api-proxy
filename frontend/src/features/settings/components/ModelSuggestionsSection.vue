<template>
  <section aria-labelledby="model-suggestions-title">
    <div class="section-heading">
      <div>
        <h2 id="model-suggestions-title" class="text-lg font-bold">模型建议</h2>
        <p class="text-sm text-muted-foreground">
          给每个模型选择生效的渠道协议。删除建议不影响渠道已有的映射和默认模型。
        </p>
      </div>
    </div>
    <UiAlert v-if="notice" :type="notice.type" class="mb-4" role="status">
      {{ notice.message }}
    </UiAlert>
    <p v-if="loading" class="text-sm text-muted-foreground" role="status">正在加载模型建议…</p>
    <UiButton v-else-if="!loaded" variant="tonal" @click="load">重新加载</UiButton>
    <div v-else class="space-y-5">
      <div class="flex flex-wrap items-start gap-3">
        <UiTextarea
          v-model="newNames"
          label="新模型名"
          hint="每行一个模型名，加入列表后再选协议。"
          rows="2"
          class="min-w-48 flex-1"
        />
        <UiButton variant="tonal" :disabled="!hasNewNames" @click="addModels">加入列表</UiButton>
      </div>
      <p v-if="entries.length" class="text-sm text-muted-foreground">
        候选 {{ entries.length }} · 已启用 {{ entries.filter(item => item.protocols.length).length }} · 未选择协议
        {{ entries.filter(item => !item.protocols.length).length }}
      </p>
      <p v-if="!entries.length" class="text-sm text-muted-foreground">还没有模型建议。</p>
      <ul v-else class="divide-y divide-border border-y border-border">
        <li v-for="entry in entries" :key="entry.name" class="flex flex-wrap items-center gap-x-4 gap-y-2 py-3">
          <span class="min-w-36 flex-1 break-all font-mono text-sm">{{ entry.name }}</span>
          <span
            v-for="key in entry.protocols.filter(key => !API_TABS.includes(key))"
            :key="key"
            class="text-sm text-warning"
            >协议已失效 · {{ key }}</span
          >
          <UiSelect
            v-model="entry.protocols"
            :items="protocolOptions"
            :return-object="false"
            :label="`${entry.name} 的生效协议`"
            placeholder="未启用"
            multiple
            inline-chips
            closable-chips
            class="min-w-48 flex-2"
          />
          <UiButton variant="text" color="error" :aria-label="`删除 ${entry.name}`" @click="removeModel(entry.name)"
            >删除</UiButton
          >
        </li>
      </ul>
      <SettingsSaveAction :loading="saving" :disabled="!dirty || hasNewNames" @click="save"
        >保存模型建议</SettingsSaveAction
      >
    </div>
  </section>
</template>

<script setup lang="ts">
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import { API_TABS, API_TAB_LABELS } from '@/features/channels'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiTextarea from '@/shared/ui/field/Textarea.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import type { useModelSuggestions } from '@/features/settings/composables/useModelSuggestions'

const props = defineProps<{ editor: ReturnType<typeof useModelSuggestions> }>()
const { entries, newNames, loaded, loading, saving, notice, hasNewNames, dirty, load, addModels, removeModel, save } =
  props.editor
const protocolOptions = API_TABS.map(value => ({ value, title: API_TAB_LABELS[value] }))
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
