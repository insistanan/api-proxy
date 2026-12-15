<template>
  <UiCard class="skills-list-card">
    <UiTable class="skills-table">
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
          <th scope="col">
            <button
              type="button"
              class="skill-lang-header"
              :title="displayLanguage === 'zh' ? '当前显示中文，点击切换为英文' : '当前显示英文，点击切换为中文'"
              :aria-label="
                displayLanguage === 'zh' ? 'Skill，当前中文，点击切换为英文显示' : 'Skill，当前英文，点击切换为中文显示'
              "
              @click="displayLanguage = displayLanguage === 'zh' ? 'en' : 'zh'"
            >
              <span>Skill</span>
              <span class="skill-lang-pill">
                <UiIcon icon="mdi-swap-horizontal" size="x-small" />
                {{ displayLanguage === 'zh' ? '中' : 'EN' }}
              </span>
            </button>
          </th>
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
        <tr v-for="skill in visibleSkills" :key="mergeCopies ? skill.name : `${skill.locationKey}:${skill.name}`">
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
              <UiTooltip :text="skill.note || ''" :disabled="!skill.note" location="top"
                ><template #activator
                  ><button type="button" class="skill-name-button font-medium" @click="openSkill(skill)">
                    {{ displaySkillName(skill)
                    }}<UiTooltip v-if="skill.hasTranslation" text="已翻译" location="top"
                      ><template #activator
                        ><UiIcon icon="mdi-translate" size="x-small" color="primary" class="ml-1" /></template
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
            <button
              v-if="mergeCopies && (grouped.get(skill.name)?.length ?? 0) > 1"
              type="button"
              class="mt-1 block text-xs text-primary hover:underline"
              @click="mergeCopies = false"
            >
              查看全部 {{ grouped.get(skill.name)?.length }} 份
            </button>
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
            <div v-if="canManageAgents(skill)">
              <button
                type="button"
                class="toggle-targets text-left text-sm text-primary"
                :aria-expanded="expanded.has(skill.name)"
                @click="toggleTargets(skill.name)"
              >
                {{ expanded.has(skill.name) ? '收起' : '展开' }}客户端 · 已启用
                {{ managedAgentItems.filter(agent => isAgentEnabled(skill.name, agent.key)).length }}
              </button>
              <div class="agent-targets flex-wrap gap-1" :class="{ expanded: expanded.has(skill.name) }">
                <button
                  v-for="agent in managedAgentItems"
                  :key="agent.key"
                  type="button"
                  :disabled="!!togglingKey || loading || !!catalog.error.value"
                  :aria-pressed="isAgentEnabled(skill.name, agent.key)"
                  class="agent-toggle-chip rounded-control border border-input px-2 text-xs disabled:opacity-60"
                  :class="
                    isAgentCopyMissing(skill.name, agent.key)
                      ? 'text-warning'
                      : isAgentEnabled(skill.name, agent.key)
                        ? 'bg-primary text-primary-foreground border-primary'
                        : hasUnmanagedAgentCopy(skill.name, agent.key)
                          ? 'border-dashed border-primary/55 text-foreground'
                          : 'text-muted-foreground'
                  "
                  :title="agentToggleTitle(skill, agent)"
                  @click="toggleSkillAgent(skill, agent.key)"
                >
                  {{ agent.label
                  }}{{
                    isAgentCopyMissing(skill.name, agent.key)
                      ? ' · 待补齐'
                      : isAgentEnabled(skill.name, agent.key)
                        ? ' ✓'
                        : ''
                  }}
                </button>
              </div>
              <p
                v-if="toggleFailure?.name === skill.name"
                role="alert"
                class="mt-1 break-words text-xs text-destructive"
              >
                {{ toggleFailure.message }}
              </p>
            </div>
            <span v-else class="text-xs text-muted-foreground">只读</span>
          </td>
          <td>
            <TooltipButton
              text="复制路径"
              icon="mdi-folder-marker-outline"
              :aria-label="`复制 ${skill.name} 的路径`"
              @click="copySkillPath(skill.path)"
            />
          </td>
          <td class="text-right whitespace-nowrap">
            <TooltipButton
              text="查看与翻译"
              icon="mdi-text-box-search-outline"
              :disabled="loading"
              @click="openSkill(skill)"
            />
            <TooltipButton
              text="一键翻译名称和内容"
              icon="mdi-translate"
              color="primary"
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
              @click="translateSkillFromList(skill)"
            />
            <TooltipButton
              :text="skill.readOnly ? '只读来源不可复制' : '复制到其他 Agent'"
              icon="mdi-content-copy"
              :disabled="skill.readOnly || batchRunning || translationInProgress"
              @click="openCopy(skill)"
            />
            <TooltipButton
              :text="skill.readOnly ? '只读来源不可删除' : '删除'"
              icon="mdi-delete"
              :disabled="skill.readOnly || batchRunning || translationInProgress"
              color="error"
              @click="confirmDelete(skill)"
            />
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
        aria-label="技能列表分页"
      />
    </div>
  </UiCard>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import type { ManagedSkill } from '@/types'
import UiCard from '@/shared/ui/card/Card.vue'
import UiCheckbox from '@/shared/ui/check/Checkbox.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import {
  batchRunning,
  batchStarting,
  translationInProgress
} from '@/features/extensions/skills/composables/translationBatch'
import { sourceName } from '@/features/extensions/skills/composables/skillsCatalog'
import { skillStateKey } from '@/features/extensions/skills/composables/skillTranslation'
import { useSkillsPage } from '@/features/extensions/skills/composables/skillsPage'

const expanded = ref(new Set<string>())
function toggleTargets(name: string) {
  if (expanded.value.has(name)) expanded.value.delete(name)
  else expanded.value.add(name)
}

const { catalog, translation } = useSkillsPage()
const {
  loading,
  displayLanguage,
  filteredSkills,
  grouped,
  mergeCopies,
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
  hasUnmanagedAgentCopy,
  hasProjectCopy,
  canManageAgents,
  togglingKey,
  toggleFailure,
  toggleSkillAgent,
  displaySkillName,
  displaySkillDescription,
  openCopy,
  confirmDelete,
  copySkillPath,
  isNameSelected,
  toggleSelectName,
  allVisibleSelected,
  toggleSelectAllVisible
} = catalog
const { translationStates, openSkill, translateSkillFromList } = translation

function agentToggleTitle(skill: ManagedSkill, agent: { key: string; label: string }) {
  if (isAgentEnabled(skill.name, agent.key)) return `停用 ${agent.label}`
  if (!hasProjectCopy(skill.name)) {
    return hasUnmanagedAgentCopy(skill.name, agent.key)
      ? `归档到项目并将 ${agent.label} 现有副本纳入托管`
      : `归档到项目并启用 ${agent.label}`
  }
  return hasUnmanagedAgentCopy(skill.name, agent.key)
    ? `${agent.label} 已有本地副本，点击纳入托管并用项目版本同步`
    : `启用 ${agent.label}，并用项目版本替换同名目录`
}
</script>

<style scoped>
@reference "@/styles/index.css";

.skills-list-card {
  @apply overflow-hidden;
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
  @apply whitespace-normal [overflow-wrap:anywhere];
}
.skills-pagination {
  @apply flex items-center justify-between flex-wrap gap-3 [padding:12px_16px] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)];
}
.skill-name-button {
  @apply [overflow-wrap:anywhere] [background:none] border-0 [color:inherit] cursor-pointer [font:inherit] p-0 text-left no-underline;
}
.skill-name-button:hover {
  @apply text-primary underline;
}
.skill-lang-header {
  @apply inline-flex items-center gap-1.5 border-0 bg-transparent p-0 text-inherit [font:inherit] cursor-pointer rounded-control transition-colors hover:text-primary;
}
.skill-lang-pill {
  @apply inline-flex items-center gap-0.5 rounded-full border border-border bg-muted/60 px-1.5 py-0.5 text-[11px] font-medium leading-none text-muted-foreground transition-colors;
}
.skill-lang-header:hover .skill-lang-pill {
  @apply border-primary/50 text-primary;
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
.agent-targets {
  display: flex;
}
.toggle-targets {
  display: none;
}
@media (max-width: 960px) {
  .skills-table :deep(table),
  .skills-table :deep(tbody) {
    display: block;
    min-width: 0;
  }
  .skills-table :deep(colgroup) {
    display: none;
  }
  .skills-table :deep(thead tr) {
    display: flex;
    align-items: center;
  }
  .skills-table :deep(thead th:nth-child(n + 3)) {
    display: none;
  }
  .skills-table :deep(tbody tr) {
    display: grid;
    grid-template-columns: 2.75rem minmax(0, 1fr) auto;
    border-block-start: 1px solid var(--border);
  }
  .skills-table :deep(tbody tr td) {
    min-width: 0;
    border: 0;
    padding: 0.375rem 0.5rem;
  }
  .skills-table :deep(tbody td:nth-child(1)) {
    grid-row: 1 / span 3;
  }
  .skills-table :deep(tbody td:nth-child(2)),
  .skills-table :deep(td[colspan]) {
    grid-column: 2 / -1;
  }
  .skills-table :deep(tbody td:nth-child(5)) {
    grid-column: 2 / -1;
  }
  .skills-table :deep(tbody td:nth-child(7)) {
    grid-column: 2 / -1;
    white-space: normal;
  }
  .toggle-targets {
    display: block;
    min-height: 2.5rem;
  }
  .agent-targets:not(.expanded) {
    display: none;
  }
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
