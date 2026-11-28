<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { nodesApi, systemApi } from '@/api'
import type { ChangelogEntry, NodeItem } from '@/types/api'

const props = defineProps<{
  show: boolean
  mode: 'single' | 'batch'
  node?: NodeItem | null
  batchIds?: number[]
  targetVersion?: string
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
  upgraded: []
}>()

const message = useMessage()
const loading = ref(false)
const submitting = ref(false)
const entries = ref<ChangelogEntry[]>([])

const batchCount = computed(() => props.batchIds?.length ?? 0)
const title = computed(() => {
  if (props.mode === 'batch') {
    return `批量更新被控程序 (${batchCount.value} 台)`
  }
  return props.node ? `一键更新被控 - ${props.node.name}` : '一键更新被控'
})

const fromVer = computed(() => (props.mode === 'single' ? props.node?.agent_version || '' : ''))
const toVer = computed(() => props.targetVersion || '')

watch(
  () => [props.show, fromVer.value, toVer.value] as const,
  async ([show, from, to], _, onCleanup) => {
    entries.value = []
    loading.value = Boolean(show && to)
    if (!show || !to) return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    try {
      const next = await systemApi.changelog(from || undefined, to, controller.signal)
      if (!controller.signal.aborted) entries.value = next
    } catch {
      // Missing release notes do not prevent starting an update.
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  },
  { immediate: true },
)

function sectionTagType(name: string): 'info' | 'success' | 'warning' | 'error' | 'default' {
  if (name.includes('新功能')) return 'info'
  if (name.includes('修复')) return 'success'
  if (name.includes('性能')) return 'warning'
  if (name.includes('安全')) return 'error'
  return 'default'
}

async function handleConfirm() {
  submitting.value = true
  try {
    if (props.mode === 'batch') {
      if (!props.batchIds?.length) return
      const res = await nodesApi.batchUpgrade(props.batchIds)
      message.success(`已排队更新 ${res.queued} 台节点`)
    } else if (props.node) {
      await nodesApi.upgrade(props.node.id)
      message.success(`已向节点「${props.node.name}」下发更新指令`)
    }
    emit('upgraded')
    emit('update:show', false)
  } catch (err) {
    message.error(err instanceof Error ? err.message : '发起更新失败')
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <n-modal
    :show="show"
    preset="card"
    :title="title"
    style="width: 560px; max-width: 94vw"
    @update:show="emit('update:show', $event)"
  >
    <div class="ver-banner">
      <template v-if="mode === 'single' && node">
        <span>版本变更：</span>
        <span class="mono">{{ node.agent_version || '未知' }}</span>
        <span>→</span>
        <strong class="mono">{{ toVer || '最新版本' }}</strong>
      </template>
      <template v-else>
        <span>目标版本：</span>
        <strong class="mono">{{ toVer || '最新版本' }}</strong>
        <span style="margin-left: 8px; color: var(--fg-text-2)">共 {{ batchCount || 0 }} 台可升级在线节点</span>
      </template>
    </div>

    <n-spin :show="loading">
      <div v-if="entries.length > 0" class="cl-list">
        <div v-for="entry in entries" :key="entry.version" class="cl-entry">
          <div class="cl-head">
            <strong class="mono">{{ entry.version }}</strong>
            <span class="cl-date mono">{{ entry.date }}</span>
          </div>
          <div v-for="(items, sec) in entry.sections" :key="sec" class="cl-sec">
            <div v-if="items && items.length" class="cl-sec-wrap">
              <n-tag size="tiny" :type="sectionTagType(String(sec))" :bordered="false" round>{{ sec }}</n-tag>
              <ul class="cl-ul">
                <li v-for="(line, i) in items" :key="i">{{ line }}</li>
              </ul>
            </div>
          </div>
        </div>
      </div>
      <div v-else-if="!loading" class="cl-empty">暂无此版本范围的更新日志。更新会校验文件 SHA-256，候选程序启动异常时可回滚。</div>
    </n-spin>

    <div class="cl-foot">
      <n-button @click="emit('update:show', false)">取消</n-button>
      <n-button type="primary" :loading="submitting" :disabled="mode === 'batch' && !batchCount" @click="handleConfirm">
        {{ mode === 'batch' ? '确认批量更新' : '确认更新' }}
      </n-button>
    </div>
  </n-modal>
</template>

<style scoped>
.ver-banner {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 9px 12px;
  border-radius: 8px;
  background: var(--fg-primary-soft);
  color: var(--fg-primary);
  font-size: 13px;
  margin-bottom: 14px;
}

.cl-list {
  max-height: 320px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.cl-entry {
  padding: 12px;
  border-radius: 9px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
}

.cl-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.cl-date {
  font-size: 11.5px;
  color: var(--fg-text-3);
}

.cl-sec-wrap {
  margin-top: 6px;
}

.cl-ul {
  margin: 4px 0 0;
  padding-left: 18px;
  font-size: 12.5px;
  color: var(--fg-text-2);
  line-height: 1.6;
}

.cl-empty {
  padding: 20px 12px;
  text-align: center;
  font-size: 12.5px;
  color: var(--fg-text-2);
  background: var(--fg-surface-2);
  border-radius: 8px;
}

.cl-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 16px;
}
</style>
