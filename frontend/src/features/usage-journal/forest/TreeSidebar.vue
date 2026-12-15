<template>
  <aside
    class="absolute inset-x-0 bottom-0 z-20 max-h-[52%] overflow-y-auto border-t border-border bg-popover text-popover-foreground p-4 shadow-lg md:inset-y-0 md:left-auto md:right-0 md:max-h-none md:w-[340px] md:border-l md:border-t-0"
    aria-label="树木详情"
    @keydown.esc.stop="emit('close')"
  >
    <header class="flex items-center justify-between gap-2">
      <div>
        <p class="text-xs text-muted-foreground">{{ labels[tree.kind] }} · {{ conditionNames[tree.condition] }}</p>
        <h3 class="mt-1 break-all text-lg font-semibold">
          {{ treeName(tree) }} <span v-if="dirty" class="text-xs font-normal text-warning">未保存</span>
        </h3>
      </div>
      <UiButton variant="text" :disabled="busy" aria-label="关闭树木详情" @click="emit('close')">关闭</UiButton>
    </header>
    <div class="mx-auto h-36 w-48 md:h-44">
      <ForestPreview
        :label="treeName(tree)"
        :kind="tree.kind"
        :tree-style="draft.style"
        :variant="tree.variant"
        :accessory="draft.accessory"
        :condition="tree.condition"
      />
    </div>
    <p class="text-xs leading-5 text-muted-foreground">{{ origins[tree.kind] }} · {{ plantedOn }}</p>
    <div v-if="cost" class="mt-4 rounded-control border border-warning/30 bg-warning/5 p-3 text-sm">
      <p>{{ tree.condition === 'destroyed' ? '带上花种，让熟悉的树荫在原处回来。' : '修好折枝，浇一点晨露。' }}</p>
      <p class="mt-2 text-xs">需要 {{ resourceText(cost) }}</p>
      <UiButton
        class="mt-2"
        size="small"
        :disabled="busy || !hasMaterials(world.resources, cost)"
        @click="emit('recover')"
        >{{ tree.condition === 'destroyed' ? '重新种下' : '照料这棵树' }}</UiButton
      >
    </div>
    <form class="mt-4 space-y-4" @submit.prevent="emit('save')">
      <fieldset :disabled="busy" class="space-y-4">
        <label class="block text-sm"
          >名字<input
            :value="draft.name"
            class="field-surface mt-1 w-full p-2"
            maxlength="30"
            :placeholder="styles[tree.kind][tree.style]"
            @input="update({ name: ($event.target as HTMLInputElement).value })"
        /></label>
        <label class="block text-sm"
          >树种<select
            :value="draft.style"
            class="field-surface mt-1 w-full p-2"
            @change="update({ style: Number(($event.target as HTMLSelectElement).value) })"
          >
            <option v-for="option in availableStyles" :key="option.index" :value="option.index">
              {{ option.name }}
            </option>
          </select></label
        >
        <div>
          <p class="mb-2 text-sm">随身饰品</p>
          <div class="flex flex-wrap gap-2" aria-label="饰品预览">
            <UiButton
              size="small"
              :variant="!draft.accessory ? 'tonal' : 'outlined'"
              :aria-pressed="!draft.accessory"
              @click="update({ accessory: '' })"
              >不佩戴</UiButton
            >
            <UiButton
              v-for="item in accessories"
              :key="item.id"
              size="small"
              :variant="draft.accessory === item.id ? 'tonal' : 'outlined'"
              :aria-pressed="draft.accessory === item.id"
              @click="item.owned ? update({ accessory: item.id }) : emit('shop')"
              >{{ item.name }}{{ item.owned ? '' : ' · 去商城' }}</UiButton
            >
          </div>
          <p class="mt-2 text-xs text-muted-foreground">点选后在地图预览，保存后生效。</p>
        </div>
        <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
        <div class="sticky bottom-0 flex flex-wrap justify-between gap-2 border-t border-border bg-popover py-2">
          <UiButton variant="text" @click="emit('move')">换个位置</UiButton
          ><UiButton type="submit" :loading="busy" :disabled="!dirty">保存</UiButton>
        </div>
      </fieldset>
    </form>
  </aside>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { formatDate } from '@/shared/utils/datetime'
import type { ForestTree, ForestWorld } from '@/types/forest'
import UiButton from '@/shared/ui/button/Button.vue'
import ForestPreview from '@/features/usage-journal/forest/ForestPreview.vue'
import {
  labels,
  origins,
  conditionNames,
  treeName,
  styles,
  hasMaterials,
  resourceText
} from '@/features/usage-journal/forest/store'
const props = defineProps<{
  tree: ForestTree
  world: ForestWorld
  draft: { name: string; style: number; accessory: string }
  dirty: boolean
  busy: boolean
  error: string
  timeZone: string
}>()
const emit = defineEmits<{
  'update:draft': [value: typeof props.draft]
  close: []
  save: []
  move: []
  recover: []
  shop: []
}>()
const update = (input: Partial<typeof props.draft>) => emit('update:draft', { ...props.draft, ...input })
const plantedOn = computed(() => formatDate(props.tree.planted, props.timeZone))
const cost = computed(() =>
  props.tree.condition === 'healthy'
    ? undefined
    : props.tree.condition === 'destroyed'
      ? props.world.ecology.replantCost
      : props.world.ecology.repairCost
)
const accessories = computed(() => props.world.ornaments.filter(item => item.category === 'accessory'))
const availableStyles = computed(() =>
  styles[props.tree.kind].flatMap((name, index) => {
    const allowed =
      index < 4
        ? props.tree.kind !== 'usage' || props.world.level >= [1, 5, 15, 30][index]
        : props.world.ornaments.some(
            item => item.owned && item.category === 'species' && item.kind === props.tree.kind && item.style === index
          )
    return allowed ? [{ name, index }] : []
  })
)
</script>
