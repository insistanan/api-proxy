<template>
  <section aria-labelledby="export-title">
    <h2 id="export-title" class="mb-5 text-lg font-semibold">导入导出配置</h2>
    <UiAlert type="warning" class="mb-4"
      >导出的配置包包含渠道密钥和服务地址。请保存在受信任的位置，不要公开分享。</UiAlert
    >
    <p>
      导出网关当前生效的配置压缩包（<code>api-proxy-config.zip</code>），包含 <code>config.json</code> 与
      <code>settings/</code> 下的拆分配置（通用提示词、Skills 目录、对话复盘与内置 Skill
      设置）。页面上未保存的修改不会导出。
    </p>
    <p class="mt-2 text-sm text-muted-foreground">
      导入支持本工具导出的 <code>.zip</code> 压缩包及旧版单文件
      <code>config.json</code>：校验通过后将直接替换磁盘配置并在当前运行的网关中立即生效，无需重启。
    </p>
    <p class="mt-2 text-sm text-muted-foreground">
      配置包不包含外观偏好、模型建议、MCP / Skills
      内容、客户端配置、启动环境变量或数据库（含内容安全放行条目与统计）；完整迁移需另行备份。
    </p>
    <UiAlert v-if="notice" :type="notice.type" class="mt-5">
      {{ notice.message }}
    </UiAlert>
    <input
      ref="fileInput"
      class="hidden"
      type="file"
      accept=".zip,.json,application/zip,application/json"
      @change="handleFileSelected"
    />
    <div class="settings-actions">
      <UiButton
        color="primary"
        prepend-icon="mdi-download"
        :loading="exporting"
        :disabled="importing"
        @click="downloadConfig"
        >导出配置包 (.zip)</UiButton
      >
      <UiButton
        variant="outlined"
        prepend-icon="mdi-upload"
        :loading="importing"
        :disabled="exporting || saving"
        @click="triggerImport"
        >导入配置 (.zip / .json)</UiButton
      >
    </div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import type { useConfigTransfer } from '@/features/settings/composables/useConfigTransfer'

const props = defineProps<{ editor: ReturnType<typeof useConfigTransfer> }>()
const { saving, exporting, importing, notice, fileInput, downloadConfig, triggerImport, handleFileSelected } =
  props.editor
</script>

<style scoped src="@/features/settings/styles/settings.css"></style>
