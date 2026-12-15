<template>
  <img
    v-if="url && !error"
    decoding="async"
    :src="url"
    :alt="alt"
    :class="$attrs.class"
    @error="error = '图片无法显示'"
  />
  <span
    v-else
    :class="$attrs.class"
    class="inline-flex items-center justify-center bg-muted p-2 text-xs text-muted-foreground"
    :role="error ? 'alert' : 'status'"
    >{{ error || '加载图片中' }}</span
  >
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { apiErrorText } from '@/shared/services/http'
import { loadMediaUrl } from '@/features/insights/groupchat/services/media-cache'

defineOptions({ inheritAttrs: false })
const props = defineProps<{ id: string; alt: string }>()
const auth = useAuthStore()
const url = ref('')
const error = ref('')

watch(
  () => [props.id, auth.generation] as const,
  async ([id, generation]) => {
    url.value = ''
    error.value = ''
    if (!id || !auth.isAuthenticated) return
    try {
      const loaded = await loadMediaUrl(id, generation)
      if (props.id === id && auth.generation === generation) url.value = loaded
    } catch (err) {
      if (props.id === id && auth.generation === generation) error.value = apiErrorText(err)
    }
  },
  { immediate: true }
)
</script>
