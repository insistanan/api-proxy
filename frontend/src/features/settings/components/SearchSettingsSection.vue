<template>
  <section aria-labelledby="search-settings-title">
    <div class="section-heading flex flex-wrap items-center justify-between gap-2">
      <h2 id="search-settings-title" class="text-lg font-bold">联网搜索</h2>
      <UiButton
        variant="outlined"
        size="small"
        to="/channels/search"
        target="_blank"
        rel="noopener"
        prepend-icon="mdi-cog"
        >管理搜索渠道（新标签页）</UiButton
      >
    </div>
    <UiAlert v-if="notice" :type="notice.type" class="mb-4">{{ notice.message }}</UiAlert>
    <p v-if="loading" role="status">正在读取搜索渠道…</p>
    <UiForm v-else-if="draft" @submit.prevent="save">
      <p class="mb-3 text-sm text-muted-foreground">搜索与正文读取可分别指定渠道。关闭管理标签页后，在此核对修改。</p>
      <div class="grid gap-4 md:grid-cols-2">
        <UiSelect
          v-model="draft.defaultSearchId"
          label="默认搜索渠道"
          :items="choices('search')"
          item-title="title"
          item-value="value"
        />
        <UiSelect
          v-model="draft.defaultReadId"
          label="默认正文读取渠道"
          :items="choices('read')"
          item-title="title"
          item-value="value"
        />
      </div>
      <div class="mt-5 grid gap-4 md:grid-cols-3">
        <UiInput v-model.number="draft.maxResults" label="单次结果上限（条）" type="number" min="1" max="100" />
        <UiInput v-model.number="draft.maxChars" label="正文上限（字符）" type="number" min="1" max="1000000" />
        <UiInput v-model.number="draft.timeoutSeconds" label="请求超时（秒）" type="number" min="1" max="300" />
      </div>
      <SettingsSaveAction type="submit" :loading="saving" :disabled="!dirty">保存联网搜索设置</SettingsSaveAction>
    </UiForm>
    <UiButton v-else variant="outlined" prepend-icon="mdi-refresh" @click="load">重新加载</UiButton>
  </section>
</template>

<script setup lang="ts">
import UiForm from '@/shared/ui/form/Form.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import SettingsSaveAction from '@/features/settings/components/SettingsSaveAction.vue'
import type { useSearchSettings } from '@/features/settings/composables/useSearchSettings'
const props = defineProps<{ editor: ReturnType<typeof useSearchSettings>; saving: boolean }>()
const { loading, load, draft, choices, notice, save, dirty } = props.editor
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
