<template>
  <div>
    <p v-if="!members.length" class="py-5 text-sm leading-7 text-muted-foreground">
      暂无群成员。开启群聊后，成员会随工作日记的积累自动加入。
    </p>
    <div class="grid grid-cols-2 gap-2 sm:grid-cols-3 xl:grid-cols-1">
      <button
        v-for="member in members"
        :key="member.key"
        type="button"
        class="flex min-w-0 items-center gap-3 rounded-control p-2 text-left hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
        @click="emit('select', member.key)"
      >
        <MemberAvatar :member="member" />
        <span class="min-w-0">
          <span class="block truncate text-sm font-medium">{{ member.nickname || member.displayName }}</span>
          <span class="block truncate text-xs text-muted-foreground">{{
            member.offlineReason ? '最近掉线' : `${member.summaryCount} 篇日记`
          }}</span>
        </span>
      </button>
    </div>
  </div>
</template>
<script setup lang="ts">
import MemberAvatar from '@/features/insights/groupchat/components/MemberAvatar.vue'
import type { ChatMember } from '@/types/insights'

defineProps<{ members: ChatMember[] }>()
const emit = defineEmits<{ select: [key: string] }>()
</script>
