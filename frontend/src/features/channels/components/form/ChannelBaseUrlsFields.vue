<template>
  <section class="border-b border-border pb-3">
    <div class="flex flex-wrap items-center justify-between gap-3 pb-2">
      <div class="flex items-center gap-2">
        <UiIcon color="primary">mdi-web</UiIcon>
        <span class="font-bold">{{ form.useFullUrl ? '完整请求地址 *' : '基础 URL *' }}</span>
        <UiBadge size="x-small" variant="tonal">{{ urls.length }} 个</UiBadge>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UiButton size="small" variant="tonal" :loading="running" :disabled="!enabledURLs.length" @click="measure()"
          >一键测速并排序</UiButton
        >
        <UiSwitch v-model="autoCompleteUrl" label="自动补全请求地址" />
      </div>
    </div>
    <div class="space-y-3 pt-2">
      <p class="text-xs text-muted-foreground">
        {{
          form.useFullUrl
            ? '按填写的完整地址请求，不再追加版本号或接口路径。'
            : '支持多个上游地址；网关自动补全对应接口路径。'
        }}
        禁用项保留，保存后不参与请求和探测。
      </p>
      <p class="text-xs text-muted-foreground">
        网关按当前代理测速，耗时包含建连，不携带密钥。地址越靠前优先级越高，测速不代表模型可用。
      </p>
      <p v-if="notice" class="text-xs text-muted-foreground" role="status">{{ notice }}</p>
      <div v-for="(url, index) in urls" :key="index" class="space-y-1 rounded-control border border-border p-3">
        <div class="flex flex-wrap items-center gap-2">
          <UiInput
            :model-value="url"
            :aria-label="`上游地址 ${index + 1}`"
            class="min-w-0 grow"
            :rules="[rules.required, rules.baseUrls]"
            @update:model-value="updateUrl(index, String($event ?? ''))"
          />
          <UiSwitch
            :model-value="!form.disabledBaseUrls.includes(url.trim())"
            :label="form.disabledBaseUrls.includes(url.trim()) ? '已禁用' : '已启用'"
            :aria-label="`启用上游地址 ${index + 1}`"
            @update:model-value="setEnabled(url, Boolean($event))"
          />
          <UiButton
            size="small"
            variant="tonal"
            :loading="pending.includes(url.trim())"
            :disabled="running || !enabledURLs.includes(url.trim())"
            :aria-label="`测速上游地址 ${index + 1}`"
            @click="measure(url)"
            >测速</UiButton
          >
          <UiButton icon variant="text" :aria-label="`复制上游地址 ${index + 1}`" @click="copyUrl(url)"
            ><UiIcon>mdi-content-copy</UiIcon></UiButton
          >
          <UiButton
            v-if="urls.length > 1"
            icon
            variant="text"
            :aria-label="index === 0 ? '将地址移到末位' : '将地址移到首位'"
            @click="moveUrl(index)"
            ><UiIcon>{{ index === 0 ? 'mdi-arrow-down-bold' : 'mdi-arrow-up-bold' }}</UiIcon></UiButton
          >
          <UiButton
            icon
            variant="text"
            color="error"
            :aria-label="`删除上游地址 ${index + 1}`"
            @click="removeUrl(index)"
            ><UiIcon>mdi-close</UiIcon></UiButton
          >
        </div>
        <div v-if="!form.useFullUrl" class="break-all text-xs text-muted-foreground">请求地址：{{ preview(url) }}</div>
        <p
          v-if="results[url.trim()]"
          class="break-all text-xs"
          :class="results[url.trim()].reachable ? 'text-muted-foreground' : 'text-destructive'"
          role="status"
        >
          {{
            results[url.trim()].reachable
              ? `${Math.round(results[url.trim()].latencyMs)} ms · HTTP ${results[url.trim()].statusCode}`
              : results[url.trim()].error
          }}
        </p>
      </div>
      <div class="flex items-end gap-2">
        <UiInput
          v-model="newUrl"
          label="添加上游地址"
          :placeholder="form.useFullUrl ? '输入完整请求地址' : 'https://api.example.com'"
          class="min-w-0 grow"
          :rules="urls.length ? [] : [rules.required]"
          @keydown.enter.prevent="addUrl"
        />
        <UiButton variant="tonal" :disabled="!newUrl.trim()" @click="addUrl">添加</UiButton>
      </div>
      <p v-if="error" class="text-xs text-destructive" role="alert">{{ error }}</p>
      <p
        v-if="urls.length && urls.every(url => form.disabledBaseUrls.includes(url.trim()))"
        class="text-xs text-muted-foreground"
        role="status"
      >
        所有地址均已禁用，该渠道无法发送请求。
      </p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import type { useChannelModal } from '@/features/channels/composables/useChannelModal'
import { deduplicateBaseUrls } from '@/features/channels/composables/useChannelEditor'
import { buildEndpointPreviews } from '@/features/channels/utils/upstreamEndpointPreview'
import { useURLLatency } from '@/features/channels/composables/useURLLatency'

const props = defineProps<{ editor: ReturnType<typeof useChannelModal> }>()
const { form, baseUrlsText, autoCompleteUrl, rules, channelType } = props.editor
const urls = ref<string[]>([])
const { copyText } = useClipboard()
watch(
  baseUrlsText,
  value => {
    if (value !== urls.value.join('\n')) urls.value = value.split('\n').filter(Boolean)
  },
  { immediate: true }
)
const newUrl = ref('')
const error = ref('')
const writeUrls = (values: string[]) => {
  urls.value = values
  baseUrlsText.value = values.join('\n')
}
const { results, pending, running, notice, enabledURLs, measure, invalidate } = useURLLatency(form, urls, writeUrls)
watch(() => [props.editor.channel.value, channelType.value, props.editor.saving.value], invalidate, { flush: 'sync' })
async function copyUrl(url: string) {
  error.value = (await copyText(url)) ? '' : '复制地址失败，请检查浏览器剪贴板权限'
}
const preview = (url: string) =>
  buildEndpointPreviews({
    baseUrls: [url],
    channelType: channelType.value,
    serviceType: form.serviceType,
    model: form.defaultModel,
    useFullUrl: form.useFullUrl
  })[0]
function setEnabled(url: string, enabled: boolean) {
  const address = url.trim()
  form.disabledBaseUrls = form.disabledBaseUrls.filter(value => value !== address)
  if (!enabled) form.disabledBaseUrls.push(address)
}
function updateUrl(index: number, value: string) {
  const values = [...urls.value]
  const previous = values[index].trim()
  if (form.disabledBaseUrls.includes(previous)) {
    form.disabledBaseUrls = form.disabledBaseUrls.map(url => (url === previous ? value.trim() : url))
  }
  values[index] = value
  writeUrls(values)
}
function addUrl() {
  const value = newUrl.value.trim()
  const valid = rules.baseUrls(value)
  if (valid !== true) {
    error.value = valid
    return
  }
  const next = deduplicateBaseUrls({ baseUrl: '', baseUrls: [...urls.value, value], useFullUrl: form.useFullUrl })
  if (next.length <= urls.value.length) {
    error.value = '该地址已存在'
    return
  }
  writeUrls(next)
  newUrl.value = ''
  error.value = ''
}
function removeUrl(index: number) {
  setEnabled(urls.value[index], true)
  writeUrls(urls.value.filter((_, i) => i !== index))
}
function moveUrl(index: number) {
  const values = [...urls.value]
  const [url] = values.splice(index, 1)
  if (index === 0) values.push(url)
  else values.unshift(url)
  writeUrls(values)
}
</script>
