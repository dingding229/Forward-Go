<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { settingsApi } from '@/api'
import { formatTime } from '@/utils/format'
import type { IpDataSettings } from '@/types/api'
import SvgIcon from '@/components/SvgIcon.vue'

const message = useMessage()

const data = ref<IpDataSettings | null>(null)
const loading = ref(false)
const saving = ref(false)
const triggering = ref(false)

let pollTimer: number | null = null

const intervalOptions = [
  { label: '每周', value: 7 },
  { label: '每月', value: 30 },
]

function clearPoll() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

function schedulePoll() {
  clearPoll()
  if (data.value?.updating) {
    pollTimer = window.setTimeout(async () => {
      const prevUpdating = Boolean(data.value?.updating)
      await loadData(true)
      if (prevUpdating && data.value && !data.value.updating) {
        if (data.value.last_error) {
          message.error(`离线 IP 数据更新失败：${data.value.last_error}`)
        } else {
          message.success('离线 IP 数据已更新')
        }
      }
    }, 2000)
  }
}

async function loadData(silent = false) {
  if (!silent) loading.value = true
  try {
    data.value = await settingsApi.ipdata()
    schedulePoll()
  } catch (err) {
    if (!silent) message.error(err instanceof Error ? err.message : '加载离线 IP 数据状态失败')
  } finally {
    loading.value = false
  }
}

async function savePrefs(autoUpdate: boolean, intervalDays: number) {
  saving.value = true
  try {
    data.value = await settingsApi.saveIpdata({
      auto_update: autoUpdate,
      interval_days: intervalDays,
    })
    message.success('已保存更新设置')
  } catch (err) {
    message.error(err instanceof Error ? err.message : '保存设置失败')
    await loadData(true)
  } finally {
    saving.value = false
  }
}

async function handleTriggerUpdate() {
  triggering.value = true
  try {
    await settingsApi.triggerIpdataUpdate()
    message.info('已开始更新离线 IP 数据')
    await loadData(true)
  } catch (err) {
    message.error(err instanceof Error ? err.message : '触发更新失败')
  } finally {
    triggering.value = false
  }
}

onMounted(() => {
  loadData()
})

onUnmounted(() => {
  clearPoll()
})
</script>

<template>
  <n-card size="small" class="fg-card paired-card" title="离线 IP 数据" data-testid="ipdata-settings">
    <n-spin :show="loading && !data">
      <div v-if="data" class="ipdata-body">
        <div class="source-list">
          <div v-for="src in data.sources" :key="src.key" class="source-item">
            <div class="source-head">
              <a :href="src.url" target="_blank" rel="noopener noreferrer" class="source-name">
                {{ src.name }}
              </a>
              <div class="source-tags">
                <n-tag size="tiny" :bordered="false">{{ src.license }}</n-tag>
                <n-tag
                  size="tiny"
                  :type="src.origin === 'downloaded' ? 'success' : 'default'"
                  :bordered="false"
                  round
                >
                  {{ src.origin === 'downloaded' ? '已在线更新' : '镜像内置' }}
                </n-tag>
              </div>
            </div>
            <div class="source-meta mono">
              <span>版本：{{ src.version || '—' }}</span>
              <span>更新：{{ src.updated_at ? formatTime(src.updated_at) : '—' }}</span>
            </div>
          </div>
        </div>

        <n-alert v-if="data.last_error" type="error" :bordered="false" style="margin-top: 10px">
          上次更新失败：{{ data.last_error }}
        </n-alert>

        <div class="pref-row">
          <div class="pref-left">
            <span class="pref-label">自动更新</span>
            <n-switch
              :value="data.auto_update"
              :loading="saving"
              @update:value="(v: boolean) => savePrefs(v, data!.interval_days)"
            />
          </div>
          <div class="pref-right">
            <span class="pref-label">更新频率</span>
            <n-select
              :value="data.interval_days"
              :options="intervalOptions"
              :disabled="!data.auto_update || saving"
              size="small"
              style="width: 100px"
              @update:value="(v: number) => savePrefs(data!.auto_update, v)"
            />
          </div>
        </div>
      </div>
      <n-empty v-else-if="!loading" description="暂无离线 IP 数据信息" size="small" />
    </n-spin>

    <div class="card-actions">
      <n-button
        type="primary"
        secondary
        :loading="triggering || Boolean(data?.updating)"
        :disabled="Boolean(data?.updating)"
        @click="handleTriggerUpdate"
      >
        <template #icon><SvgIcon name="refresh" :size="14" /></template>
        {{ data?.updating ? '正在更新...' : '立即更新' }}
      </n-button>
    </div>
  </n-card>
</template>

<style scoped>
.source-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.source-item {
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
}

.source-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.source-name {
  font-weight: 600;
  font-size: 13px;
  color: var(--fg-primary);
  text-decoration: none;
}

.source-name:hover {
  text-decoration: underline;
}

.source-tags {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.source-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 14px;
  margin-top: 6px;
  font-size: 11.5px;
  color: var(--fg-text-3);
}

.pref-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 12px;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--fg-surface-2);
  border: 1px solid var(--fg-border-subtle);
}

.pref-left,
.pref-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.pref-label {
  font-size: 12.5px;
  color: var(--fg-text-2);
}
</style>
