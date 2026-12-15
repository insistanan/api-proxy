import { computed, ref } from 'vue'

export function clearProviderAPIKey(provider: {
  apiKey?: string
  apiKeyMasked?: string
  apiKeyPresent?: boolean
  apiKeyAction?: 'keep' | 'replace' | 'remove'
}) {
  Object.assign(provider, {
    apiKey: '',
    apiKeyMasked: '',
    apiKeyPresent: false,
    apiKeyAction: 'remove'
  })
}

export function useCredentialDraft(showReplacement = false) {
  const value = ref('')
  const masked = ref('')
  const present = ref(false)
  const removed = ref(false)
  const action = computed(() => (value.value ? 'replace' : removed.value ? 'remove' : 'keep'))
  let originallyPresent = false

  function load(saved: boolean, preview: string) {
    value.value = ''
    masked.value = preview
    present.value = originallyPresent = saved
    removed.value = false
  }

  function update(next = value.value) {
    value.value = next
    if (next) removed.value = false
    if (showReplacement) present.value = Boolean(next) || (originallyPresent && !removed.value)
  }

  function clear() {
    value.value = masked.value = ''
    present.value = false
    removed.value = true
  }

  return { value, masked, present, action, load, update, clear }
}
