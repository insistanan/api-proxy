export type MemoKind = 'text' | 'todo'
export type MemoStatus = 'pending' | 'in_progress' | 'completed' | 'cancelled'

export interface MemoInput {
  kind: MemoKind
  title: string
  category: string
  content: string
  status: MemoStatus | ''
}

export interface MemoAttachment {
  id: string
  name: string
  size: number
  mediaType: string
  sha256: string
}

export interface MemoEntry extends MemoInput {
  id: string
  attachments: MemoAttachment[]
  createdAt: number
  updatedAt: number
  revision: string
}

export interface MemoEdit extends MemoInput {
  revision: string
  keepAttachments: string[]
}
