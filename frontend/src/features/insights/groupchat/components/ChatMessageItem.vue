<template>
  <p
    v-if="message.kind === 'system'"
    class="mx-auto max-w-xl break-words text-center text-xs leading-6 text-muted-foreground"
  >
    {{ message.content }}
  </p>
  <article v-else class="flex items-start gap-3">
    <button
      type="button"
      class="shrink-0 rounded-full focus-visible:outline-2 focus-visible:outline-primary"
      :aria-label="`查看${name}的资料`"
      @click="emit('select-member', message.memberKey)"
    >
      <MemberAvatar :member="member" :fallback-name="name" />
    </button>
    <div class="min-w-0 max-w-[85%] sm:max-w-[min(75%,76ch)] [overflow-wrap:anywhere]">
      <p class="mb-1.5 text-xs text-muted-foreground">
        {{ name }}
        <time class="ml-2" :datetime="new Date(message.visibleAt).toISOString()">{{
          formatClockTime(message.visibleAt)
        }}</time>
      </p>
      <div class="rounded-panel rounded-tl-control border border-border bg-surface px-3 py-2.5 sm:px-4 sm:py-3">
        <button
          v-if="message.kind === 'image'"
          type="button"
          class="block max-w-full text-left"
          :aria-label="`放大图片：${caption}`"
          @click="emit('preview', message)"
        >
          <MediaImage
            :id="message.mediaId"
            :alt="caption"
            class="h-52 sm:h-72 max-w-full rounded-control object-contain"
          />
          <span v-if="message.content" class="mt-2 block text-sm">{{ message.content }}</span>
        </button>
        <p
          v-else
          class="whitespace-pre-wrap break-words text-sm leading-7"
          :class="message.kind === 'drawing' ? 'text-muted-foreground' : ''"
        >
          {{ message.content }}
        </p>
      </div>
    </div>
  </article>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import MemberAvatar from '@/features/insights/groupchat/components/MemberAvatar.vue'
import MediaImage from '@/features/insights/groupchat/components/MediaImage.vue'
import { formatClockTime } from '@/shared/utils/datetime'
import type { ChatMember, ChatMessage } from '@/types/insights'

const props = defineProps<{ message: ChatMessage; member?: ChatMember }>()
const emit = defineEmits<{ 'select-member': [key: string]; preview: [message: ChatMessage] }>()
const name = computed(() => props.member?.nickname || props.member?.displayName || props.message.memberKey)
const caption = computed(() => props.message.content || '群聊配图')
</script>
