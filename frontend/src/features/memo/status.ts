import type { MemoStatus } from '@/types/memo'

export const memoStatuses: { value: MemoStatus; title: string; icon: string; tone: string }[] = [
  { value: 'pending', title: '未进行', icon: 'mdi-clock-outline', tone: 'bg-warning/12 text-warning' },
  { value: 'in_progress', title: '正在处理', icon: 'mdi-progress-clock', tone: 'bg-info/12 text-info' },
  { value: 'completed', title: '已完成', icon: 'mdi-check-circle-outline', tone: 'bg-success/12 text-success' },
  { value: 'cancelled', title: '已取消', icon: 'mdi-close-circle', tone: 'bg-destructive/10 text-destructive' }
]

export const memoAccept =
  '.png,.jpg,.jpeg,.gif,.webp,.bmp,.ico,.md,.doc,.docx,.xls,.xlsx,.ppt,.pptx,.mp3,.mp4,.html,.htm'
export const statusFor = (status: string) => memoStatuses.find(item => item.value === status)
