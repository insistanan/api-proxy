import type { FingerprintSample } from '@/types/model-fingerprint'

export const fingerprintSampleStates: Record<FingerprintSample['state'], string> = {
  waiting: '正在采样',
  complete: '已完成',
  truncated: '被截断',
  failed: '失败',
  cancelled: '已停止'
}

export function fingerprintSampleAppearance(state?: FingerprintSample['state']) {
  switch (state) {
    case 'complete':
      return { surface: 'bg-success/10 text-success', text: 'text-success', bar: 'bg-success' }
    case 'failed':
      return { surface: 'bg-destructive/10 text-destructive', text: 'text-destructive', bar: 'bg-destructive' }
    case 'truncated':
    case 'cancelled':
      return { surface: 'bg-warning/10 text-warning', text: 'text-warning', bar: 'bg-warning' }
    case 'waiting':
      return {
        surface: 'bg-primary/10 text-primary',
        text: 'text-primary',
        bar: 'bg-primary motion-safe:animate-pulse'
      }
    default:
      return { surface: 'bg-muted text-muted-foreground', text: 'text-muted-foreground', bar: 'bg-border' }
  }
}

export function conciseError(message: string) {
  return `${message.replace(/\s+/g, ' ').slice(0, 140)}…`
}
