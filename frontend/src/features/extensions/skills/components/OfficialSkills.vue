<template>
  <UiButton variant="tonal" size="small" prepend-icon="mdi-puzzle-outline" :disabled="disabled" @click="show"
    >官方技能</UiButton
  >
  <AppDialog v-model="open" title="官方技能" size="md" :busy="busy">
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <UiSelect
      v-model="targets"
      :disabled="busy"
      :items="extraInstallLocations"
      item-title="agent"
      item-value="key"
      multiple
      label="同时安装到（可选）"
    />
    <section
      v-for="item in items"
      :key="item.id"
      class="flex flex-wrap items-center justify-between gap-3 border-t border-border py-4"
    >
      <div>
        <h3 class="font-semibold">{{ item.name }} · {{ item.version }}</h3>
        <p class="text-sm text-muted-foreground">{{ item.requirements }}</p>
        <p v-if="item.conflict" class="text-sm">本地同名或已修改，请先处理冲突</p>
        <p v-else-if="item.installed" class="text-sm">已安装 {{ item.installed }}</p>
      </div>
      <div class="flex gap-2">
        <UiButton size="small" variant="text" :disabled="busy" @click="showSettings(item.id)">打开设置</UiButton>
        <UiButton
          v-if="!item.conflict && (!item.installed || item.update)"
          size="small"
          color="primary"
          :disabled="busy"
          @click="install(item)"
          >{{ item.update ? '更新' : '安装' }}</UiButton
        >
      </div>
    </section>
  </AppDialog>
</template>
<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { apiRequest, apiJSON, apiErrorText } from '@/shared/services/http'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

defineProps<{ disabled: boolean }>()
const emit = defineEmits<{ installed: [] }>()
type Item = {
  id: string
  name: string
  version: string
  installed: string
  revision: string
  update: boolean
  conflict: boolean
  requirements: string
}
const { catalog, rememberList } = useSkillsPage()
const { extraInstallLocations } = catalog
const router = useRouter()
const targets = ref<string[]>([])
const open = ref(false)
const busy = ref(false)
const items = ref<Item[]>([])
const error = ref('')
async function showSettings(id: string) {
  try {
    rememberList()
    const failure = await router.push({
      path: '/settings',
      query: { section: 'official-skills' },
      hash: `#official-${id}-heading`
    })
    if (!failure) open.value = false
  } catch (cause) {
    error.value = apiErrorText(cause)
  }
}

async function show() {
  open.value = true
  error.value = ''
  busy.value = true
  try {
    items.value = await apiRequest<Item[]>('/skills/official')
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
async function install({ id, revision }: Item) {
  if (busy.value) return
  busy.value = true
  try {
    await apiJSON('/skills/official/install', 'POST', { id, revision, targets: targets.value })
    items.value = []
    emit('installed')
    await show()
  } catch (cause) {
    error.value = apiErrorText(cause)
  } finally {
    busy.value = false
  }
}
</script>
