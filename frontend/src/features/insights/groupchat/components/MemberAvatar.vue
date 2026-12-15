<template>
  <MediaImage
    v-if="member?.avatarMediaId"
    :id="member.avatarMediaId"
    :alt="name"
    class="size-11 shrink-0 rounded-full object-cover"
  />
  <img v-else-if="source" :src="source" :alt="name" class="size-11 shrink-0 rounded-full object-cover" />
  <span
    v-else
    class="flex size-11 shrink-0 items-center justify-center rounded-full bg-primary/10 font-semibold text-primary"
    :aria-label="name"
    >{{ name.slice(0, 1) }}</span
  >
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { ChatMember } from '@/types/insights'
import MediaImage from '@/features/insights/groupchat/components/MediaImage.vue'
import claude from '@/features/insights/groupchat/assets/avatars/claude.webp'
import deepseek from '@/features/insights/groupchat/assets/avatars/deepseek.webp'
import doubao from '@/features/insights/groupchat/assets/avatars/doubao.webp'
import gemini from '@/features/insights/groupchat/assets/avatars/gemini.webp'
import glm from '@/features/insights/groupchat/assets/avatars/glm.webp'
import gpt from '@/features/insights/groupchat/assets/avatars/gpt.webp'
import grok from '@/features/insights/groupchat/assets/avatars/grok.webp'
import kimi from '@/features/insights/groupchat/assets/avatars/kimi.webp'
import minimax from '@/features/insights/groupchat/assets/avatars/minimax.webp'
import qwen from '@/features/insights/groupchat/assets/avatars/qwen.webp'
const props = defineProps<{ member?: ChatMember; fallbackName?: string }>()
const avatars: Record<string, string> = { claude, deepseek, doubao, gemini, glm, gpt, grok, kimi, minimax, qwen }
const source = computed(() => avatars[props.member?.family || ''])
const name = computed(
  () => props.member?.nickname || props.member?.displayName || props.member?.key || props.fallbackName || ''
)
</script>
