<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { nodesApi } from '@/api'
import { copyText } from '@/utils/format'
import type { NodeInstallResponse } from '@/types/api'
import SvgIcon from './SvgIcon.vue'

const props = defineProps<{
  show: boolean
  nodeId: number | null
  nodeName?: string
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
}>()

const message = useMessage()
const loading = ref(false)
const installData = ref<NodeInstallResponse | null>(null)
const errorMsg = ref('')

const archText = computed(() => {
  const list = installData.value?.arch
  return Array.isArray(list) && list.length > 0 ? list.join(' / ') : 'amd64 / arm64'
})

async function loadInstall() {
  if (!props.nodeId) return
  loading.value = true
  errorMsg.value = ''
  try {
    installData.value = await nodesApi.install(props.nodeId)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : '获取安装命令失败'
  } finally {
    loading.value = false
  }
}

watch(
  () => [props.show, props.nodeId] as const,
  ([show, id]) => {
    if (show && id) {
      loadInstall()
    }
  },
)

async function handleCopy(text: string) {
  const ok = await copyText(text)
  if (ok) {
    message.success('已复制到剪贴板')
  } else {
    message.error('复制失败，请手动选中复制')
  }
}
</script>

<template>
  <n-modal
    :show="show"
    preset="card"
    :title="nodeName ? `被控程序安装 - ${nodeName}` : '被控程序安装'"
    style="width: 680px; max-width: 94vw"
    @update:show="emit('update:show', $event)"
  >
    <n-spin :show="loading">
      <n-alert v-if="errorMsg" type="error" :bordered="false" style="margin-bottom: 12px">
        {{ errorMsg }}
      </n-alert>

      <div v-if="installData" class="install-sections">
        <div class="section">
          <div class="section-header">
            <span class="section-title">安装 / 升级</span>
            <n-button size="small" type="primary" secondary @click="handleCopy(installData.install)">
              <template #icon><SvgIcon name="copy" :size="14" /></template>
              一键复制
            </n-button>
          </div>
          <pre class="code-block cmd-wrap">{{ installData.install }}</pre>
          <div class="section-meta">
            <span>需 root 权限与 systemd</span>
            <span>·</span>
            <span>支持架构：<span class="mono">{{ archText }}</span></span>
            <span>·</span>
            <span>重复执行即可升级 fwd-agent 或更换 Token</span>
          </div>
        </div>

        <div class="section">
          <div class="section-header">
            <span class="section-title danger-title">卸载</span>
            <n-button size="small" type="error" secondary @click="handleCopy(installData.uninstall)">
              <template #icon><SvgIcon name="copy" :size="14" /></template>
              复制卸载命令
            </n-button>
          </div>
          <pre class="code-block cmd-wrap danger-code">{{ installData.uninstall }}</pre>
          <div class="danger-hint">
            警告：执行卸载将停止并移除 fwd-agent 服务，同时删除被控上的全部转发规则与本地状态。
          </div>
        </div>

        <n-alert type="warning" :bordered="false" :show-icon="true" class="token-tip">
          节点 Token 等同于节点密码，请妥善保管，切勿泄露。
        </n-alert>
      </div>
    </n-spin>
  </n-modal>
</template>

<style scoped>
.install-sections {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}

.section-title {
  font-size: 14px;
  font-weight: 600;
}

.danger-title {
  color: #dc2626;
}

.cmd-wrap {
  white-space: pre-wrap;
  word-break: break-all;
}

.danger-code {
  border-color: rgba(220, 38, 38, 0.28);
}

.section-meta {
  margin-top: 8px;
  font-size: 12.5px;
  opacity: 0.72;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.danger-hint {
  margin-top: 6px;
  font-size: 12.5px;
  color: #dc2626;
}

.token-tip {
  font-size: 12.5px;
}
</style>
