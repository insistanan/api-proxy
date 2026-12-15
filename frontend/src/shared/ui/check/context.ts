import type { InjectionKey, Ref } from 'vue'
export const radioKey: InjectionKey<{
  name: string
  disabled: Ref<boolean>
  value: Ref<unknown>
  select: (value: unknown) => void
}> = Symbol('radio-group')
