<template>
  <div class="space-y-3">
    <label class="block text-sm"
      >寻找树木<input v-model="search" class="field-surface mt-1 w-full p-2" placeholder="输入树名、树种或编号"
    /></label>
    <div class="flex flex-wrap gap-2 text-sm">
      <select v-model="kind" aria-label="树木类型" class="field-surface p-2">
        <option value="">全部树木</option>
        <option v-for="k in kinds" :key="k" :value="k">{{ labels[k] }}</option>
      </select>
      <select v-model="accessory" aria-label="饰品筛选" class="field-surface p-2">
        <option value="">全部饰品</option>
        <option value="none">未戴饰品</option>
        <option v-for="item in accessories" :key="item.id" :value="item.id">{{ item.name }}</option>
      </select>
      <label class="flex items-center gap-2"><input v-model="care" type="checkbox" />只看待照料</label>
    </div>
    <p role="status" class="text-xs text-muted-foreground">找到 {{ filtered.length }} 棵树</p>
    <div class="max-h-[50vh] space-y-1 overflow-y-auto">
      <button
        v-for="tree in page"
        :key="tree.id"
        :aria-pressed="tree.id === selected"
        class="flex min-h-12 w-full items-center justify-between gap-3 rounded-control border border-border px-3 py-2 text-left hover:bg-muted focus-visible:outline-primary"
        @click="emit('select', tree)"
      >
        <span class="min-w-0 break-all"
          >{{ tree.id === selected ? '当前 · ' : '' }}{{ treeName(tree) }}
          <span class="text-xs text-muted-foreground">#{{ tree.id }} · {{ labels[tree.kind] }}</span></span
        ><span class="text-xs" :class="tree.condition === 'healthy' ? 'text-muted-foreground' : 'text-warning'">{{
          conditionNames[tree.condition]
        }}</span>
      </button>
      <p v-if="!page.length" class="py-6 text-center text-sm text-muted-foreground">
        没有找到相符的树木。<UiButton
          v-if="trees.length"
          variant="text"
          @click="
            () => {
              search = kind = accessory = ''
              care = false
            }
          "
          >清除筛选</UiButton
        >
      </p>
    </div>
    <UiButton v-if="page.length < filtered.length" variant="text" @click="limit += 100">再看 100 棵</UiButton>
  </div>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { ForestTree, ForestShopItem } from '@/types/forest'
import UiButton from '@/shared/ui/button/Button.vue'
import { kinds, labels, treeName, styles, conditionNames } from '@/features/usage-journal/forest/store'
const props = defineProps<{ trees: ForestTree[]; selected?: number; accessories: ForestShopItem[] }>()
const emit = defineEmits<{ select: [tree: ForestTree] }>()
const search = ref(''),
  kind = ref(''),
  accessory = ref(''),
  care = ref(false),
  limit = ref(100)
const filtered = computed(() =>
  props.trees.filter(
    tree =>
      (!kind.value || tree.kind === kind.value) &&
      (!care.value || tree.condition !== 'healthy') &&
      (!accessory.value || (accessory.value === 'none' ? !tree.accessory : tree.accessory === accessory.value)) &&
      `${treeName(tree)} ${styles[tree.kind][tree.style]} ${tree.id}`.includes(search.value.trim())
  )
)
const page = computed(() => filtered.value.slice(0, limit.value))
watch([search, kind, accessory, care], () => {
  limit.value = 100
})
</script>
