<template>
  <UiCard elevation="0" class="skills-list-card">
    <div v-if="selectedCount > 0" class="batch-bar">
      <span class="text-sm text-muted-foreground" role="status">已选 {{ selectedCount }} 个 Skill</span>
      <div class="flex items-center gap-1">
        <UiButton size="small" variant="tonal" prepend-icon="mdi-account-group-outline" @click="openBatchGroup"
          >设置分组</UiButton
        >
        <UiTooltip text="复制到其他 Agent" location="top" theme="dark"
          ><template #activator="{ props }"
            ><UiButton
              v-bind="props"
              size="small"
              variant="text"
              icon="mdi-content-copy"
              :disabled="batchRunning || translationInProgress"
              :aria-label="`复制 ${selectedCount} 个 Skill 到其他 Agent`"
              @click="openBatchCopy" /></template
        ></UiTooltip>
        <UiTooltip text="批量翻译选中技能" location="top" theme="dark"
          ><template #activator="{ props }"
            ><UiButton
              v-bind="props"
              size="small"
              variant="text"
              icon="mdi-translate"
              color="primary"
              :disabled="batchRunning || batchStarting || translationInProgress"
              :aria-label="`批量翻译 ${selectedCount} 个选中的 Skill`"
              @click="translateSelected" /></template
        ></UiTooltip>
        <span class="mx-1 h-4 w-px bg-border/80" aria-hidden="true"></span>
        <UiTooltip text="删除选中技能的全部副本" location="top" theme="dark"
          ><template #activator="{ props }"
            ><UiButton
              v-bind="props"
              size="small"
              variant="tonal"
              icon="mdi-delete"
              color="error"
              :disabled="batchRunning || translationInProgress"
              :aria-label="`删除 ${selectedCount} 个选中的 Skill`"
              @click="openBatchDelete" /></template
        ></UiTooltip>
        <UiButton size="small" variant="outlined" @click="clearSelection">取消选择</UiButton>
      </div>
    </div>
    <UiTable fixed-header density="comfortable" class="skills-table">
      <colgroup>
        <col class="select-column" />
        <col class="skill-column" />
        <col class="source-column" />
        <col class="status-column" />
        <col class="agents-column" />
        <col class="path-column" />
        <col class="actions-column" />
      </colgroup>
      <thead>
        <tr>
          <th scope="col">
            <UiCheckbox
              :model-value="allVisibleSelected"
              density="comfortable"
              hide-details
              aria-label="全选当前页 Skill"
              @update:model-value="toggleSelectAllVisible"
            />
          </th>
          <th scope="col">Skill</th>
          <th scope="col">来源</th>
          <th scope="col">状态</th>
          <th scope="col">启用 Agent</th>
          <th scope="col">路径</th>
          <th scope="col" class="text-right">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="!loading && filteredSkills.length === 0">
          <td colspan="7" class="text-center text-muted-foreground py-10">未发现符合条件的 Skill</td>
        </tr>
        <tr v-for="skill in visibleSkills" :key="`${skill.locationKey}:${skill.name}`">
          <td class="select-cell">
            <UiCheckbox
              :model-value="isNameSelected(skill.name)"
              density="comfortable"
              hide-details
              :aria-label="`选择 ${skill.name}`"
              @update:model-value="value => toggleSelectName(skill.name, !!value)"
            />
          </td>
          <td>
            <div class="flex items-center flex-wrap gap-1">
              <UiTooltip :text="skill.note || ''" :disabled="!skill.note" location="top" theme="dark"
                ><template #activator="{ props }"
                  ><button v-bind="props" type="button" class="skill-name-button font-medium" @click="openSkill(skill)">
                    {{ displaySkillName(skill)
                    }}<UiTooltip v-if="skill.hasTranslation" text="已翻译" location="top" theme="dark"
                      ><template #activator="{ props: tipProps }"
                        ><UiIcon
                          v-bind="tipProps"
                          icon="mdi-translate"
                          size="x-small"
                          color="primary"
                          class="ml-1" /></template
                    ></UiTooltip></button></template
              ></UiTooltip>
              <UiBadge
                v-if="skill.group"
                size="x-small"
                label
                prepend-icon="mdi-account-group-outline"
                :class="['group-chip', { 'group-chip--active': groupFilter === skill.group }]"
                title="点击筛选此分组"
                @click="filterByGroup(skill.group)"
                >{{ skill.group }}</UiBadge
              >
            </div>
            <div class="text-xs text-muted-foreground skill-description">
              {{ displaySkillDescription(skill) || '未读取到说明' }}
            </div>
          </td>
          <td>
            <UiBadge
              size="small"
              label
              :color="skill.readOnly ? 'info' : undefined"
              :class="['source-chip', { 'source-chip--active': agentFilter === skill.locationKey }]"
              title="点击筛选此来源"
              @click="filterByAgent(skill.locationKey)"
              >{{ sourceName(skill.agent) }}</UiBadge
            >
            <div v-if="skill.readOnly" class="text-xs text-muted-foreground mt-1">只读来源</div>
            <div v-if="skill.locationKey === 'project'" class="mt-1 break-all text-xs text-muted-foreground">
              {{ skill.repository || '未关联上游' }}
            </div>
          </td>
          <td class="status-cell">
            <UiBadge size="small" :color="skill.valid ? 'success' : 'warning'" label>{{
              skill.valid ? '有效' : skill.issue || '需检查'
            }}</UiBadge>
          </td>
          <td class="agent-toggles-cell">
            <div v-if="skill.locationKey === 'project'" class="flex flex-wrap gap-1">
              <UiBadge
                v-for="agent in managedAgentItems"
                :key="agent.key"
                size="x-small"
                label
                :color="isAgentCopyMissing(skill.name, agent.key) ? 'warning' : isAgentEnabled(skill.name, agent.key) ? 'primary' : undefined"
                :variant="isAgentEnabled(skill.name, agent.key) ? 'flat' : 'outlined'"
                :prepend-icon="isAgentEnabled(skill.name, agent.key) && !isAgentCopyMissing(skill.name, agent.key) ? 'mdi-check' : undefined"
                :disabled="togglingKey === `${skill.name}:${agent.key}`"
                class="agent-toggle-chip"
                :title="isAgentCopyMissing(skill.name, agent.key)
                  ? `${agent.label}：已勾选，副本缺失，等待补齐；点击可取消勾选`
                  : isAgentEnabled(skill.name, agent.key) ? `停用 ${agent.label}` : `启用 ${agent.label}，并用项目版本替换同名目录`"
                @click="toggleSkillAgent(skill.name, agent.key)"
              >
                {{ agent.label }}{{ isAgentCopyMissing(skill.name, agent.key) ? ' · 待补齐' : '' }}
              </UiBadge>
            </div>
            <span v-else class="text-xs text-muted-foreground">—</span>
          </td>
          <td>
            <UiTooltip text="复制路径" location="top" theme="dark"
              ><template #activator="{ props }"
                ><UiButton
                  v-bind="props"
                  icon="mdi-folder-marker-outline"
                  variant="text"
                  size="small"
                  :aria-label="`复制 ${skill.name} 的路径`"
                  @click="copySkillPath(skill.path)" /></template
            ></UiTooltip>
          </td>
          <td class="text-right whitespace-nowrap">
            <UiTooltip text="查看与翻译" location="top" theme="dark"
              ><template #activator="{ props }"
                ><UiButton
                  v-bind="props"
                  icon="mdi-text-box-search-outline"
                  variant="text"
                  size="small"
                  :disabled="loading"
                  @click="openSkill(skill)" /></template
            ></UiTooltip>
            <UiTooltip text="一键翻译名称和内容" location="top" theme="dark"
              ><template #activator="{ props }"
                ><UiButton
                  v-bind="props"
                  icon="mdi-translate"
                  color="primary"
                  variant="text"
                  size="small"
                  :loading="translationStates[skillStateKey(skill)]?.translating"
                  :disabled="
                    loading ||
                    !skill.valid ||
                    skill.hasTranslation ||
                    translationInProgress ||
                    batchStarting ||
                    batchRunning
                  "
                  :aria-label="`一键翻译 ${skill.name} 的名称和内容`"
                  @click="translateSkillFromList(skill)" /></template
            ></UiTooltip>
            <UiTooltip :text="skill.readOnly ? '只读来源不可复制' : '复制到其他 Agent'" location="top" theme="dark"
              ><template #activator="{ props }"
                ><UiButton
                  v-bind="props"
                  icon="mdi-content-copy"
                  :disabled="skill.readOnly || batchRunning || translationInProgress"
                  variant="text"
                  size="small"
                  @click="openCopy(skill)" /></template
            ></UiTooltip>
            <UiTooltip :text="skill.readOnly ? '只读来源不可删除' : '删除'" location="top" theme="dark"
              ><template #activator="{ props }"
                ><UiButton
                  v-bind="props"
                  icon="mdi-delete"
                  :disabled="skill.readOnly || batchRunning || translationInProgress"
                  color="error"
                  variant="text"
                  size="small"
                  @click="confirmDelete(skill)" /></template
            ></UiTooltip>
          </td>
        </tr>
      </tbody>
    </UiTable>
    <div class="skills-pagination">
      <span class="text-sm text-muted-foreground" role="status"
        >共 {{ filteredSkills.length }} 项 · 每页 {{ skillsPageSize }} 项</span
      >
      <UiPagination
        v-if="skillsPageCount > 1"
        v-model="skillsPage"
        :length="skillsPageCount"
        :total-visible="3"
        density="compact"
        aria-label="技能列表分页"
      />
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import { batchRunning, batchStarting, translationInProgress } from '@/features/extensions/skills/composables/translationBatch'
import { sourceName } from '@/features/extensions/skills/composables/skillsCatalog'
import { skillStateKey } from '@/features/extensions/skills/composables/skillTranslation'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const { catalog, translation, batch } = useSkillsPage()
const {
  loading,
  filteredSkills,
  visibleSkills,
  skillsPage,
  skillsPageSize,
  skillsPageCount,
  agentFilter,
  groupFilter,
  filterByAgent,
  filterByGroup,
  managedAgentItems,
  isAgentEnabled,
  isAgentCopyMissing,
  togglingKey,
  toggleSkillAgent,
  displaySkillName,
  displaySkillDescription,
  openCopy,
  confirmDelete,
  copySkillPath,
  selectedCount,
  selectedNames,
  isNameSelected,
  toggleSelectName,
  allVisibleSelected,
  toggleSelectAllVisible,
  clearSelection,
  openBatchGroup,
  openBatchCopy,
  openBatchDelete
} = catalog
const { translationStates, openSkill, translateSkillFromList } = translation
const { openBatchTranslation } = batch
const translateSelected = () => openBatchTranslation([...selectedNames.value])
</script>

<style scoped>
@reference "@/styles/index.css";

.skills-list-card {
  @apply overflow-hidden;
}
.batch-bar {
  @apply flex items-center justify-between flex-wrap gap-3 px-4 py-2 [border-bottom:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)];
}
.select-column {
  width: 3%;
}
.skills-table {
  @apply [max-height:min(72vh,_760px)] overflow-auto;
}
.skills-table :deep(table) {
  @apply min-w-285 [table-layout:fixed];
}
.skills-table :deep(thead th) {
  @apply sticky top-0 [z-index:2] whitespace-nowrap [background:var(--surface)] [box-shadow:0_1px_0_color-mix(in_srgb,_var(--outline)_28%,_transparent)];
}
.skill-column {
  width: 28%;
}
.source-column {
  width: 13%;
}
.status-column {
  width: 9%;
}
.agents-column {
  width: 22%;
}
.path-column {
  width: 5%;
}
.actions-column {
  width: 21%;
}
.status-cell {
  @apply whitespace-nowrap;
}
.skills-pagination {
  @apply flex items-center justify-between flex-wrap gap-3 [padding:12px_16px] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)];
}
.skill-name-button {
  @apply [background:none] border-0 [color:inherit] cursor-pointer [font:inherit] p-0 text-left no-underline;
}
.skill-name-button:hover {
  @apply text-primary underline;
}
.skill-description {
  @apply max-w-110 mt-1 line-clamp-2 whitespace-normal leading-5;
}
.agent-toggles-cell {
  @apply min-w-72;
}
.agent-toggle-chip {
  @apply min-h-8 cursor-pointer whitespace-nowrap;
}
.select-cell {
  @apply w-10;
}
.group-chip {
  @apply cursor-pointer;
}
.group-chip:hover {
  @apply [filter:brightness(0.96)];
}
.group-chip--active {
  @apply [outline:2px_solid_var(--primary)] [outline-offset:1px];
}
.source-chip {
  @apply cursor-pointer;
}
.source-chip:hover {
  @apply [filter:brightness(0.96)];
}
.source-chip--active {
  @apply [outline:2px_solid_var(--primary)] [outline-offset:1px];
}
@media (max-width: 600px) {
  .skill-description {
    @apply max-w-45;
  }
  .skills-table {
    @apply [max-height:70vh];
  }
}
</style>
