export interface PromptSnippetInput {
  title: string
  content: string
  tags: string[]
  pinned: boolean
}

export interface PromptSnippet extends PromptSnippetInput {
  id: string
  createdAt: number
  updatedAt: number
}

export type SharedPrompt = Pick<PromptSnippetInput, 'title' | 'content' | 'tags'>

export interface PromptImportResult {
  entries: PromptSnippet[]
  added: number
  skipped: number
}
